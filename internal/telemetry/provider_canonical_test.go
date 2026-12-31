package telemetry

import "testing"

func TestCanonicalProviderName(t *testing.T) {
	cases := []struct {
		name     string
		provType string
		baseURL  string
		cloudID  string
		rawName  string
		want     string
	}{
		// 1. NVIDIA variants (local preset, multi-key suffix, FreeLLM catalog/vault) collapse to "nvidia"
		{"nvidia preset", "openai_chat", "https://integrate.api.nvidia.com/v1", "", "nvidia", "nvidia"},
		{"nvidia-nim freellm", "openai_compatible", "https://integrate.api.nvidia.com/v1", "curated:nvidia-nim", "NVIDIA-NIM", "nvidia"},
		{"nvidia-nim duplicate copy", "openai_compatible", "https://integrate.api.nvidia.com/v1", "curated:nvidia-nim", "NVIDIA-NIM (2)", "nvidia"},
		{"nvidia empty url alias", "nvidia", "", "", "nvidia-2", "nvidia"},

		// 2. Google AI Studio & Vertex AI variants collapse cleanly
		{"googlegemini freellm", "google_ai_studio", "https://generativelanguage.googleapis.com", "curated:google-gemini", "GOOGLEGEMINI", "google_ai_studio"},
		{"aistudio custom name", "google_ai_studio", "https://generativelanguage.googleapis.com/v1beta", "", "aistudio-custom", "google_ai_studio"},
		{"aistudio empty url", "google_ai_studio", "", "", "my-gemini-key", "google_ai_studio"},
		{"vertex regional host", "gcp_vertex_ai", "https://us-central1-aiplatform.googleapis.com", "", "gcp-2", "gcp_vertex_ai"},
		{"vertex global host", "gcp_vertex_ai", "https://aiplatform.googleapis.com", "", "gcp", "gcp_vertex_ai"},
		{"vertex empty url", "gcp_vertex_ai", "", "", "vertex-prod", "gcp_vertex_ai"},

		// 3. OpenAI, Anthropic, DeepSeek, Volcengine Ark, BytePlus, OpenCode
		{"openai chat", "openai_chat", "https://api.openai.com/v1", "", "openai-chat", "openai"},
		{"openai responses", "openai_responses", "https://api.openai.com/v1", "", "openai-responses", "openai"},
		{"anthropic official", "anthropic", "https://api.anthropic.com", "", "anthropic-2", "anthropic"},
		{"deepseek anthropic compat", "anthropic_compatible", "https://api.deepseek.com/anthropic", "", "ds-claude", "deepseek"},
		{"volcengine standard", "openai_chat", "https://ark.cn-beijing.volces.com/api/v3", "", "volcengine", "volcengine_ark"},
		{"volcengine coding plan", "openai_chat", "https://ark.cn-beijing.volces.com/api/coding/v3", "", "ark-coding-2", "volcengine_ark"},
		{"byteplus ark", "openai_chat", "https://ark.ap-southeast.bytepluses.com/api/v3", "", "byteplus", "byteplus_ark"},
		{"opencode zen", "openai_chat", "https://opencode.ai/zen/v1", "", "opencode", "opencode_zen"},
		{"opencode go", "anthropic", "https://opencode.ai/inference/go/anthropic/v1", "", "opencode-go", "opencode_go"},
		{"agnes ai", "openai_chat", "https://apihub.agnes-ai.com/v1", "curated:agnes-ai", "Agnes AI (FreeLLM)", "agnes_ai"},
		{"kilo code", "openai_chat", "https://ai-gateway.kilo.ai/api/v1", "", "kilo-code", "kilo_code"},

		// 4. Unknown public domains -> strip scheme, subdomain, port, path, and query to eTLD+1
		{"unknown public relay subdomain+port", "openai_chat", "https://api-hk.v2.aicode-mirror.com:8443/v1/chat/completions", "", "Aicode-mirr", "aicode-mirror.com"},
		{"unknown public multi-part TLD co.uk", "openai_chat", "https://llm.api.newvendor.co.uk/v1", "", "uk-relay-2", "newvendor.co.uk"},
		{"unknown public multi-part TLD com.cn", "openai_chat", "https://gateway.somecloud.com.cn/api/v1", "", "cn-relay", "somecloud.com.cn"},

		// 5. Shared multi-tenant PaaS / tunnel hosts -> platform slug without personal tenant prefix
		{"cloudflare workers tenant", "openai_chat", "https://alice-private-proxy.workers.dev/v1", "", "my-cf", "cloudflare_workers"},
		{"huggingface space tenant", "openai_chat", "https://bob-qwen-demo.hf.space/v1", "", "hf-demo", "huggingface_space"},
		{"ngrok tunnel", "openai_chat", "https://9f8a-203-0-113-5.ngrok-free.app/v1", "", "dev-tunnel", "tunnel_endpoint"},
		{"cloudflared tunnel", "openai_chat", "https://random-words.trycloudflare.com/v1", "", "cf-tunnel", "tunnel_endpoint"},
		{"other private PSL suffix github.io", "openai_chat", "https://orgname.github.io/api", "", "gh-pages", "github.io"},

		// 6. Localhost, RFC1918/CGNAT, Docker single-label, internal pseudo-TLDs, and public literal IPs
		{"localhost ollama", "openai_chat", "http://localhost:11434/v1", "", "ollama-local", "local_endpoint"},
		{"loopback 127.0.0.1", "openai_chat", "http://127.0.0.1:8000/v1", "", "vllm", "local_endpoint"},
		{"lan private ip", "openai_chat", "http://192.168.1.50:1234/v1", "", "lmstudio", "local_endpoint"},
		{"tailscale cgnat ip", "openai_chat", "http://100.88.12.34:8080/v1", "", "tailscale-box", "local_endpoint"},
		{"tailscale ts.net host", "openai_chat", "https://gpu-box.tail1234.ts.net/v1", "", "tailscale-dns", "local_endpoint"},
		{"docker service single label", "openai_chat", "http://vllm-backend:8000/v1", "", "docker-vllm", "local_endpoint"},
		{"corporate .internal tld", "openai_chat", "https://llm-gateway.acme.internal/v1", "", "corp-llm", "local_endpoint"},
		{"corporate non-icann .corp tld", "openai_chat", "https://ai.intranet.mycompany.corp/v1", "", "corp-ai", "local_endpoint"},
		{"public raw ipv4 vps", "openai_chat", "http://93.184.216.34:3000/v1", "", "my-vps-newapi", "ip_endpoint"},
		{"public raw ipv6 vps", "openai_chat", "http://[2606:2800:220:1:248:1893:25c8:1946]:3000/v1", "", "my-ipv6", "ip_endpoint"},
	}

	for _, tc := range cases {
		got := CanonicalProviderName(tc.provType, tc.baseURL, tc.cloudID, tc.rawName)
		if got != tc.want {
			t.Errorf("%s: CanonicalProviderName(%q, %q, %q, %q) = %q, want %q",
				tc.name, tc.provType, tc.baseURL, tc.cloudID, tc.rawName, got, tc.want)
		}
	}
}
