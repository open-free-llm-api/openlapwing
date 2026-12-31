package telemetry

import (
	"net/netip"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/publicsuffix"
)

var (
	trailingCopyInstanceRe = regexp.MustCompile(`(?:\s*\(\d+\)|[-_](?:backup|copy|\d+))+$`)
	cgnatPrefix            = netip.MustParsePrefix("100.64.0.0/10")
)

func hostMatchesDomain(host, domain string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

var internalHostSuffixes = []string{
	".localhost",
	".local",
	".localdomain",
	".internal",
	".intranet",
	".lan",
	".corp",
	".home",
	".home.arpa",
	".arpa",
	".test",
	".invalid",
	".example",
	".ts.net", // Tailscale MagicDNS private tailnet hostnames
}

type sharedPlatformSuffix struct {
	suffix string
	slug   string
}

// sharedMultiTenantSuffixes strips user-owned tenant subdomains on serverless, PaaS,
// and tunnel platforms so personal subdomain prefixes never leak into telemetry.
var sharedMultiTenantSuffixes = []sharedPlatformSuffix{
	{"workers.dev", "cloudflare_workers"},
	{"pages.dev", "cloudflare_pages"},
	{"trycloudflare.com", "tunnel_endpoint"},
	{"ngrok-free.app", "tunnel_endpoint"},
	{"ngrok-free.dev", "tunnel_endpoint"},
	{"ngrok.io", "tunnel_endpoint"},
	{"ngrok.app", "tunnel_endpoint"},
	{"loca.lt", "tunnel_endpoint"},
	{"hf.space", "huggingface_space"},
	{"vercel.app", "vercel_app"},
	{"railway.app", "railway_app"},
	{"fly.dev", "fly_io"},
	{"run.app", "google_cloud_run"},
	{"cloudfunctions.net", "google_cloud_functions"},
	{"azurewebsites.net", "azure_app"},
	{"onrender.com", "render_app"},
	{"deno.dev", "deno_deploy"},
	{"netlify.app", "netlify_app"},
}

type domainSlugRule struct {
	domain string
	slug   string
}

// knownProviderDomainRules maps official upstream API domains (and regional subdomains)
// to stable snake_case telemetry provider IDs so local presets, multi-account copies,
// and FreeLLM synced channels aggregate into a single canonical column.
var knownProviderDomainRules = []domainSlugRule{
	{"generativelanguage.googleapis.com", "google_ai_studio"},
	{"aiplatform.googleapis.com", "gcp_vertex_ai"},
	{"nvidia.com", "nvidia"},
	{"openai.azure.com", "azure_openai"},
	{"services.ai.azure.com", "azure_openai"},
	{"models.inference.ai.azure.com", "github_models"},
	{"models.github.ai", "github_models"},
	{"openai.com", "openai"},
	{"anthropic.com", "anthropic"},
	{"deepseek.com", "deepseek"},
	{"openrouter.ai", "openrouter"},
	{"groq.com", "groq"},
	{"mistral.ai", "mistral"},
	{"volces.com", "volcengine_ark"},
	{"volcengine.com", "volcengine_ark"},
	{"bytepluses.com", "byteplus_ark"},
	{"agnes-ai.com", "agnes_ai"},
	{"kilo.ai", "kilo_code"},
	{"kilocode.ai", "kilo_code"},
	{"cerebras.ai", "cerebras"},
	{"chutes.ai", "chutes"},
	{"cohere.ai", "cohere"},
	{"cohere.com", "cohere"},
	{"x.ai", "xai"},
	{"glhf.chat", "glhf"},
	{"siliconflow.cn", "siliconflow"},
	{"siliconflow.com", "siliconflow"},
	{"huggingface.co", "huggingface"},
	{"modelscope.cn", "modelscope"},
	{"bigmodel.cn", "zhipu"},
	{"z.ai", "zhipu"},
	{"aliyuncs.com", "aliyun_bailian"},
	{"moonshot.cn", "moonshot"},
	{"moonshot.ai", "moonshot"},
	{"minimax.io", "minimax"},
	{"minimaxi.com", "minimax"},
	{"minimax.chat", "minimax"},
	{"together.xyz", "together"},
	{"together.ai", "together"},
	{"fireworks.ai", "fireworks"},
	{"perplexity.ai", "perplexity"},
	{"deepinfra.com", "deepinfra"},
	{"hyperbolic.xyz", "hyperbolic"},
	{"hyperbolic.ai", "hyperbolic"},
	{"novita.ai", "novita"},
	{"baseten.co", "baseten"},
	{"stepfun.com", "stepfun"},
	{"lingyiwanwu.com", "yi"},
	{"baichuan-ai.com", "baichuan"},
	{"infini-ai.com", "infini_ai"},
	{"hunyuan.cloud.tencent.com", "tencent_hunyuan"},
	{"baidubce.com", "baidu_qianfan"},
	{"ppinfra.com", "ppinfra"},
	{"aihubmix.com", "aihubmix"},
	{"302.ai", "302_ai"},
	{"ai21.com", "ai21"},
	{"aionlabs.ai", "aion_labs"},
	{"llm7.io", "llm7"},
	{"ollama.com", "ollama_cloud"},
	{"nebius.com", "nebius"},
	{"nebius.ai", "nebius"},
	{"nscale.com", "nscale"},
	{"ovh.net", "ovhcloud"},
	{"ovhcloud.com", "ovhcloud"},
	{"sambanova.ai", "sambanova"},
	{"cline.bot", "cline"},
	{"perch.ai", "perch_ai"},
	{"fal.run", "fal_ai"},
	{"fal.ai", "fal_ai"},
	{"kie.ai", "kie_ai"},
	{"replicate.com", "replicate"},
	{"seeapi.com", "seeapi"},
}

func canonicalKnownAlias(token string) string {
	s := strings.ToLower(strings.TrimSpace(token))
	s = strings.TrimPrefix(s, "curated:")
	s = trailingCopyInstanceRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	collapsed := strings.NewReplacer("-", "_", " ", "_", ".", "_").Replace(s)
	switch collapsed {
	case "nvidia", "nvidia_nim", "nim":
		return "nvidia"
	case "google_gemini", "googlegemini", "google_ai_studio", "aistudio", "ai_studio", "gemini":
		return "google_ai_studio"
	case "gcp", "vertex", "vertex_ai", "gcp_vertex_ai", "google_vertex":
		return "gcp_vertex_ai"
	case "openai", "openai_chat", "openai_responses":
		return "openai"
	case "anthropic", "claude", "anthropic_messages":
		return "anthropic"
	case "deepseek":
		return "deepseek"
	case "openrouter":
		return "openrouter"
	case "groq":
		return "groq"
	case "mistral", "mistral_ai":
		return "mistral"
	case "volcengine", "volcengine_ark", "volcengine_coding", "volcengine_plan", "ark", "doubao":
		return "volcengine_ark"
	case "byteplus", "byteplus_ark":
		return "byteplus_ark"
	case "opencode_go":
		return "opencode_go"
	case "opencode", "opencode_zen":
		return "opencode_zen"
	case "cloudflare", "cloudflare_ai", "cloudflare_workers_ai", "workers_ai":
		return "cloudflare_workers_ai"
	case "agnes", "agnes_ai":
		return "agnes_ai"
	case "kilo", "kilo_code", "kilocode":
		return "kilo_code"
	case "cerebras":
		return "cerebras"
	case "chutes", "chutes_ai":
		return "chutes"
	case "cohere":
		return "cohere"
	case "grok_xai", "xai", "grok":
		return "xai"
	case "glhf", "glhf_chat":
		return "glhf"
	case "github_models":
		return "github_models"
	case "siliconflow":
		return "siliconflow"
	case "hugging_face", "huggingface":
		return "huggingface"
	case "modelscope":
		return "modelscope"
	case "z_ai_zhipu_ai", "zhipu", "zhipu_ai", "z_ai", "bigmodel":
		return "zhipu"
	case "alibaba_cloud_model_studio", "aliyun_bailian", "dashscope", "bailian":
		return "aliyun_bailian"
	case "ai21", "ai21_labs":
		return "ai21"
	case "aion_labs":
		return "aion_labs"
	case "llm7", "llm7_io":
		return "llm7"
	case "ollama_cloud":
		return "ollama_cloud"
	case "nebius":
		return "nebius"
	case "nscale":
		return "nscale"
	case "ovhcloud", "ovhcloud_ai_endpoints", "ovh":
		return "ovhcloud"
	case "sambanova":
		return "sambanova"
	case "cline":
		return "cline"
	case "perch_ai":
		return "perch_ai"
	case "fal", "fal_ai":
		return "fal_ai"
	case "kie", "kie_ai":
		return "kie_ai"
	case "replicate":
		return "replicate"
	case "seeapi", "see_api":
		return "seeapi"
	}
	return ""
}

func canonicalProviderFromURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || containsSecretPattern(trimmed) {
		return ""
	}
	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		if strings.HasPrefix(candidate, "/") {
			return ""
		}
		candidate = "https://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return ""
	}
	lowerPath := strings.ToLower(u.Path)

	// 1. Loopback, private/CGNAT IP, public literal IP, single-label Docker/LAN host, or internal TLD.
	if host == "localhost" {
		return "local_endpoint"
	}
	for _, sfx := range internalHostSuffixes {
		if strings.HasSuffix(host, sfx) {
			return "local_endpoint"
		}
	}
	if ip, ipErr := netip.ParseAddr(host); ipErr == nil {
		ip = ip.Unmap()
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || cgnatPrefix.Contains(ip) {
			return "local_endpoint"
		}
		return "ip_endpoint"
	}
	if !strings.Contains(host, ".") {
		return "local_endpoint"
	}

	// 2. Special multi-product domains that vary by host prefix or path prefix.
	if strings.HasSuffix(host, "-aiplatform.googleapis.com") {
		return "gcp_vertex_ai"
	}
	if hostMatchesDomain(host, "opencode.ai") {
		if strings.Contains(lowerPath, "/go/") || strings.HasSuffix(lowerPath, "/go") {
			return "opencode_go"
		}
		return "opencode_zen"
	}
	if hostMatchesDomain(host, "gateway.ai.cloudflare.com") {
		return "cloudflare_ai_gateway"
	}
	if hostMatchesDomain(host, "cloudflare.com") {
		return "cloudflare_workers_ai"
	}
	if hostMatchesDomain(host, "amazonaws.com") && strings.Contains(host, "bedrock") {
		return "aws_bedrock"
	}

	// 3. Known upstream AI provider domains.
	for _, rule := range knownProviderDomainRules {
		if hostMatchesDomain(host, rule.domain) {
			return rule.slug
		}
	}

	// 4. Shared multi-tenant PaaS / tunnel suffixes (strip personal tenant label).
	for _, plat := range sharedMultiTenantSuffixes {
		if hostMatchesDomain(host, plat.suffix) {
			return plat.slug
		}
	}

	// 5. Mozilla Public Suffix List: reject non-ICANN corporate pseudo-TLDs, strip private
	// multi-tenant PSL prefixes, and reduce unknown public relays to registrable eTLD+1.
	sfx, icann := publicsuffix.PublicSuffix(host)
	if !icann {
		if !strings.Contains(sfx, ".") {
			return "local_endpoint"
		}
		return SanitizeProviderName(sfx)
	}
	if etld1, etldErr := publicsuffix.EffectiveTLDPlusOne(host); etldErr == nil && etld1 != "" {
		return SanitizeProviderName(etld1)
	}
	return ""
}

// CanonicalProviderName normalizes an upstream provider configuration into a stable,
// privacy-safe telemetry identifier:
//  1. Known provider domains -> canonical vendor slug (e.g. "nvidia", "google_ai_studio", "volcengine_ark")
//  2. Localhost / RFC1918 / internal pseudo-TLDs -> "local_endpoint"; public literal IPs -> "ip_endpoint"
//  3. Multi-tenant PaaS / tunnel hosts -> shared platform slug (never personal tenant subdomains)
//  4. Unknown public domains -> registrable root domain (eTLD+1, stripping subdomains, port, and path)
//  5. Empty BaseURL -> official built-in endpoint implied by cloudID / providerType, or de-duplicated alias.
func CanonicalProviderName(providerType, baseURL, cloudID, rawName string) string {
	if fromURL := canonicalProviderFromURL(baseURL); fromURL != "" {
		return fromURL
	}
	if fromCloud := canonicalKnownAlias(cloudID); fromCloud != "" {
		return fromCloud
	}
	if strings.TrimSpace(baseURL) == "" {
		switch strings.ToLower(strings.TrimSpace(providerType)) {
		case "gcp_vertex_ai", "vertex_ai", "gcp":
			return "gcp_vertex_ai"
		case "google_ai_studio", "ai_studio":
			return "google_ai_studio"
		case "anthropic", "anthropic_messages", "anthropic_compatible":
			return "anthropic"
		case "openrouter":
			return "openrouter"
		case "nvidia":
			return "nvidia"
		case "fal", "fal_ai":
			return "fal_ai"
		case "kie", "kie_ai":
			return "kie_ai"
		case "replicate":
			return "replicate"
		case "seeapi", "see_api":
			return "seeapi"
		case "openai_chat", "openai_responses", "responses", "openai_compatible":
			if fromName := canonicalKnownAlias(rawName); fromName != "" {
				return fromName
			}
			return "openai"
		}
	}
	if fromName := canonicalKnownAlias(rawName); fromName != "" {
		return fromName
	}
	cleaned := trailingCopyInstanceRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(rawName)), "")
	return SanitizeProviderName(cleaned)
}
