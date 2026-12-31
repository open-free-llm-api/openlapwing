package agent

import (
	"reflect"
	"testing"
)

func TestPiAndOpenCodeModelMetadataDeepSeekVolcengineAndGPT6(t *testing.T) {
	// 1. DeepSeek V4.1-Flash (vision + max reasoning) vs DeepSeek V4-Pro (text-only + max reasoning)
	piFlash := buildPiModelEntry("deepseek-flash")
	if !reflect.DeepEqual(piFlash["input"], []string{"text", "image"}) {
		t.Fatalf("deepseek-flash Pi input = %+v, want [text image]", piFlash["input"])
	}
	if tlm, _ := piFlash["thinkingLevelMap"].(map[string]interface{}); tlm["xhigh"] != "max" {
		t.Fatalf("deepseek-flash Pi thinkingLevelMap = %+v, want {xhigh: max}", piFlash["thinkingLevelMap"])
	}

	piPro := buildPiModelEntry("deepseek-v4-pro")
	if !reflect.DeepEqual(piPro["input"], []string{"text"}) {
		t.Fatalf("deepseek-v4-pro is text-only per DeepSeek Vision Guide; Pi input = %+v, want [text]", piPro["input"])
	}

	// 2. GPT-6 reasoning levels include xhigh
	piGPT6 := buildPiModelEntry("gpt-6-luna")
	if piGPT6["reasoning"] != true {
		t.Fatalf("gpt-6-luna expected reasoning=true")
	}
	if tlm, _ := piGPT6["thinkingLevelMap"].(map[string]interface{}); tlm["xhigh"] != "xhigh" {
		t.Fatalf("gpt-6-luna Pi thinkingLevelMap = %+v, want {xhigh: xhigh}", piGPT6["thinkingLevelMap"])
	}

	// 3. Volcengine Doubao-Seed reasoning levels: minimal | low | medium | high (no invalid "none" or "xhigh")
	doubaoEfforts := inferModelReasoningEfforts("doubao-seed-2-0-pro-260215")
	wantDoubao := []string{"minimal", "low", "medium", "high"}
	if !reflect.DeepEqual(doubaoEfforts, wantDoubao) {
		t.Fatalf("doubao-seed reasoning efforts = %+v, want %+v", doubaoEfforts, wantDoubao)
	}

	// 4. OpenCode v2 Direct Provider sets requireReasoning=true for both DeepSeek and Volcengine Ark / BytePlus hosts
	arkDirect := buildOpenCodeDirectProviderObject(true, "Volcengine Ark", "https://ark.cn-beijing.volces.com/api/v3", "ark-key", []string{"doubao-seed-2-0-pro-260215", "deepseek-v4-1-flash-260115"})
	compat, _ := arkDirect["compatibility"].(map[string]interface{})
	if compat["reasoningField"] != "reasoning_content" || compat["requireReasoning"] != true {
		t.Fatalf("expected Volcengine Ark OpenCode v2 compatibility.requireReasoning=true, got %+v", compat)
	}
}
