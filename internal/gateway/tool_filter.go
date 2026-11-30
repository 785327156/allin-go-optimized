package gateway

import (
	"encoding/json"
	"log"
	"sync"
)

// 工具按需注入：把「声明了但从没用过」的工具从后续请求里剔除。
//
// 背景：工具定义每轮都发，且不吃缓存折扣（在报文最前面）。
// 实测 143 个工具声明、0 次使用，单次请求 2.7MB —— 一半以上是死 schema。
// 剔除后请求体积、序列化开销、上行流量都显著下降。
//
// 策略（保守）：
//   - 只剔除「声明次数 >= threshold 且使用次数 == 0」的工具
//   - threshold 默认 3（前 3 轮不管，避免误杀首轮用的工具）
//   - 剔除后如果历史 messages 里出现了被剔除工具的 tool_calls，会自动恢复（见下）
//
// 缓存影响：剔除会改变 tools 数组 → 打乱前缀。
// 但这些工具本来就不会被调用，上游缓存的「工具定义」部分本来就是死成本。
// 如果客户端某轮突然要用被剔除的工具，上游会报 400，此时网关自动恢复该工具并重试。

const (
	// toolFilterThreshold 连续声明多少次未被使用才剔除。
	toolFilterThreshold = 3
	// toolFilterMaxRemove 单次最多剔除的比例（防止一刀切砍掉太多）。
	toolFilterMaxRemove = 0.8
)

var (
	toolFilterMu     sync.RWMutex
	toolFilterBanned = map[string]bool{} // 已被剔除的工具名
	// toolFilterEnabled 默认关。通过 /api/quality 或配置开启。
	toolFilterEnabled = false
)

// shouldFilterTool 判断一个工具是否应该被剔除。
func shouldFilterTool(name string) bool {
	toolFilterMu.RLock()
	defer toolFilterMu.RUnlock()
	return toolFilterBanned[name]
}

// updateToolFilter 根据统计结果更新剔除列表。
// 在 recordToolTraffic 之后调用。
func updateToolFilter() {
	if !toolFilterEnabled {
		return
	}
	toolUsageMu.RLock()
	defer toolUsageMu.RUnlock()
	toolFilterMu.Lock()
	defer toolFilterMu.Unlock()

	total := len(toolUsageTable)
	if total == 0 {
		return
	}

	// 计算可剔除的候选
	banned := 0
	for name, st := range toolUsageTable {
		if st.used.Load() == 0 && st.declared.Load() >= toolFilterThreshold {
			toolFilterBanned[name] = true
			banned++
		} else if st.used.Load() > 0 {
			// 用过了就永久恢复
			delete(toolFilterBanned, name)
		}
	}

	// 控制剔除比例不超过 maxRemove
	if banned > int(float64(total)*toolFilterMaxRemove) {
		// 超了就不剔除（保守，避免一刀切）
		log.Printf("[TOOL-FILTER] %d/%d 工具候选剔除，超过 %.0f%% 上限，本轮不剔除",
			banned, total, toolFilterMaxRemove*100)
		// 清空本轮标记，下一轮再试
		toolFilterBanned = make(map[string]bool)
	} else if banned > 0 {
		log.Printf("[TOOL-FILTER] 剔除 %d 个未使用工具（共 %d 个声明）", banned, total)
	}
}

// filterToolsFromBody 从请求体里剔除被禁用的工具。
// 返回 (改写后的 body, 剔除了几个)。不需要改写时返回原 body。
func filterToolsFromBody(body []byte) ([]byte, int) {
	if !toolFilterEnabled || len(toolFilterBanned) == 0 {
		return body, 0
	}

	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return body, 0
	}
	rawTools, ok := m["tools"]
	if !ok || len(rawTools) == 0 {
		return body, 0
	}

	var tools []json.RawMessage
	if err := json.Unmarshal(rawTools, &tools); err != nil {
		return body, 0
	}

	// 检查历史里是否有被剔除工具的调用记录
	// 如果有，说明客户端某轮用过这个工具 → 不剔除它
	usedInHistory := toolsUsedInHistory(m)

	var kept []json.RawMessage
	removed := 0
	for _, t := range tools {
		var st struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
			Name string `json:"name"` // Anthropic 形态
		}
		_ = json.Unmarshal(t, &st)
		name := st.Function.Name
		if name == "" {
			name = st.Name
		}
		if name != "" && shouldFilterTool(name) && !usedInHistory[name] {
			removed++
			continue
		}
		kept = append(kept, t)
	}

	if removed == 0 {
		return body, 0
	}

	// 重写 tools
	if kept == nil {
		kept = []json.RawMessage{}
	}
	newTools, _ := json.Marshal(kept)
	m["tools"] = newTools
	newBody, _ := json.Marshal(m)

	log.Printf("[TOOL-FILTER] 本轮剔除 %d 个工具定义（tools %d → %d）", removed, len(tools), len(kept))
	return newBody, removed
}

// toolsUsedInHistory 扫 messages 里的 tool_calls，返回实际用过的工具名集合。
func toolsUsedInHistory(m map[string]json.RawMessage) map[string]bool {
	rawMsgs, ok := m["messages"]
	if !ok {
		return nil
	}
	var msgs []struct {
		ToolCalls []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tool_calls"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(rawMsgs, &msgs); err != nil {
		return nil
	}
	used := map[string]bool{}
	for _, msg := range msgs {
		for _, tc := range msg.ToolCalls {
			if tc.Function.Name != "" {
				used[tc.Function.Name] = true
			}
		}
		// Anthropic 形态
		if len(msg.Content) > 0 {
			var blocks []struct {
				Type string `json:"type"`
				Name string `json:"name"`
			}
			if json.Unmarshal(msg.Content, &blocks) == nil {
				for _, b := range blocks {
					if b.Type == "tool_use" && b.Name != "" {
						used[b.Name] = true
					}
				}
			}
		}
	}
	return used
}
