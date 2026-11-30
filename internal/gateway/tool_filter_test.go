package gateway

import (
	"encoding/json"
	"testing"
)

func TestFilterToolsDisabled(t *testing.T) {
	// 默认关闭时不改写
	body := []byte(`{"tools":[{"function":{"name":"a"}},{"function":{"name":"b"}}]}`)
	out, removed := filterToolsFromBody(body)
	if removed != 0 || string(out) != string(body) {
		t.Errorf("disabled: removed=%d, want 0", removed)
	}
}

func TestFilterToolsRemovesBanned(t *testing.T) {
	toolFilterEnabled = true
	defer func() { toolFilterEnabled = false; toolFilterBanned = map[string]bool{} }()

	toolFilterBanned["a"] = true
	body := []byte(`{"model":"x","tools":[{"function":{"name":"a"}},{"function":{"name":"b"}}],"messages":[]}`)
	out, removed := filterToolsFromBody(body)
	if removed != 1 {
		t.Errorf("removed=%d, want 1", removed)
	}
	var m map[string]json.RawMessage
	json.Unmarshal(out, &m)
	var tools []struct{ Function struct{ Name string } `json:"function"` }
	json.Unmarshal(m["tools"], &tools)
	if len(tools) != 1 || tools[0].Function.Name != "b" {
		t.Errorf("kept tools = %v", tools)
	}
}

func TestFilterKeepsUsedInHistory(t *testing.T) {
	toolFilterEnabled = true
	defer func() { toolFilterEnabled = false; toolFilterBanned = map[string]bool{} }()

	toolFilterBanned["a"] = true
	body := []byte(`{"tools":[{"function":{"name":"a"}},{"function":{"name":"b"}}],"messages":[{"role":"assistant","tool_calls":[{"function":{"name":"a"}}]}]}`)
	_, removed := filterToolsFromBody(body)
	if removed != 0 {
		t.Errorf("history-used tool should be kept, removed=%d", removed)
	}
}

func TestUpdateToolFilter(t *testing.T) {
	toolFilterEnabled = true
	defer func() { toolFilterEnabled = false; toolFilterBanned = map[string]bool{} }()

	// a 声明 4 次 0 使用 → 应被剔除
	for i := 0; i < 4; i++ {
		recordToolsDeclared([]string{"a", "b"})
	}
	recordToolsUsed([]string{"b"})
	updateToolFilter()
	if !shouldFilterTool("a") {
		t.Errorf("a should be banned")
	}
	if shouldFilterTool("b") {
		t.Errorf("b should not be banned")
	}
}
