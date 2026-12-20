import React, { useEffect, useState } from 'react'
import {
  Plug,
  Copy,
  Check,
  Loader2,
  PlayCircle,
  ShieldCheck,
  Layers,
  Terminal,
  Sparkles,
  Wrench,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api, MCPAgentStatusResponse } from '../api'
import { copyToClipboard } from '../utils/clipboard'

interface McpAgentsPanelProps {
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
  onOpenPlaygroundMCP?: () => void
  onOpenProviders?: () => void
  onCountChange?: (connected: number, total: number) => void
  hideAgentCards?: boolean
  onChanged?: () => void
}

type SnippetKey =
  | 'claude'
  | 'codex'
  | 'opencode'
  | 'agy'
  | 'pi'
  | 'openclaw'
  | 'hermes'
  | 'cursor'
  | 'desktop'
  | 'stdio'

export const McpAgentsPanel: React.FC<McpAgentsPanelProps> = ({
  onNotify,
  onOpenPlaygroundMCP,
  onOpenProviders,
  onCountChange,
  hideAgentCards,
  onChanged,
}) => {
  const { t } = useTranslation()
  const [status, setStatus] = useState<MCPAgentStatusResponse | null>(null)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState<string>('')
  const [busyId, setBusyId] = useState<string>('')
  const [copiedKey, setCopiedKey] = useState<string>('')
  const [snippetTab, setSnippetTab] = useState<SnippetKey>('claude')

  const load = async () => {
    setLoading(true)
    setLoadError('')
    try {
      const res = await api.getMCPStatus()
      setStatus(res)
      if (res?.agents) {
        const connected = res.agents.filter((a) => a.configured).length
        onCountChange?.(connected, res.agents.length)
      }
    } catch (e: any) {
      setLoadError(e?.message || t('setup.unknown'))
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    void load()
  }, [])

  const handleCopy = async (key: string, text: string) => {
    if (await copyToClipboard(text)) {
      setCopiedKey(key)
      setTimeout(() => setCopiedKey(''), 1800)
    }
  }

  const handleToggle = async (agentId: string, configured: boolean) => {
    setBusyId(agentId)
    try {
      const res = configured
        ? await api.removeAgentMCP(agentId)
        : await api.applyAgentMCP(agentId)
      if (res?.agents) {
        setStatus((prev) => (prev ? { ...prev, agents: res.agents } : prev))
        const connected = res.agents.filter((a) => a.configured).length
        onCountChange?.(connected, res.agents.length)
      }
      onChanged?.()
      onNotify?.(
        configured
          ? t('multimodal.mcp_removed_toast', { agent: agentId })
          : t('multimodal.mcp_connected_toast', { agent: agentId }),
        'success'
      )
    } catch (e: any) {
      onNotify?.(e?.message || 'MCP config update failed', 'error')
    } finally {
      setBusyId('')
    }
  }

  if (loading && !status) {
    return (
      <div className="bg-panel rounded-2xl border border-slate-200/80 p-8 text-center text-xs text-label-slate-400">
        {t('common.loading')}
      </div>
    )
  }
  if (!status) {
    return (
      <div className="bg-panel rounded-2xl border border-slate-200/80 p-6 text-center space-y-2.5 text-xs">
        <p className="text-label-rose-600 font-medium">{loadError || t('setup.unknown')}</p>
        <button
          type="button"
          onClick={() => void load()}
          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-label-slate-700 font-medium cursor-pointer"
        >
          {t('setup.retry')}
        </button>
      </div>
    )
  }

  const authHeader = status.has_api_key ? { Authorization: 'Bearer <YOUR_LAPWING_API_KEY>' } : undefined
  const snippets: Record<SnippetKey, { label: string; hint: string; code: string }> = {
    claude: {
      label: 'Claude Code',
      hint: '~/.claude.json',
      code: JSON.stringify(
        {
          mcpServers: {
            lapwing: {
              type: 'http',
              url: status.endpoint,
              ...(authHeader ? { headers: authHeader } : {}),
            },
          },
        },
        null,
        2
      ),
    },
    codex: {
      label: 'Codex',
      hint: '~/.codex/config.toml',
      code: status.has_api_key
        ? `[mcp_servers.lapwing]\nurl = "${status.endpoint}"\n\n[mcp_servers.lapwing.http_headers]\nAuthorization = "Bearer <YOUR_LAPWING_API_KEY>"`
        : `[mcp_servers.lapwing]\nurl = "${status.endpoint}"`,
    },
    opencode: {
      label: 'OpenCode',
      hint: '~/.config/opencode/opencode.json',
      code: JSON.stringify(
        {
          mcp: {
            lapwing: {
              type: 'remote',
              url: status.endpoint,
              enabled: true,
              ...(authHeader ? { headers: authHeader } : {}),
            },
          },
        },
        null,
        2
      ),
    },
    agy: {
      label: 'Antigravity CLI',
      hint: '~/.gemini/config/mcp_config.json',
      code: JSON.stringify(
        {
          mcpServers: {
            lapwing: {
              serverUrl: status.endpoint,
              ...(authHeader ? { headers: authHeader } : {}),
            },
          },
        },
        null,
        2
      ),
    },
    pi: {
      label: 'Pi',
      hint: '~/.pi/agent/mcp.json',
      code: JSON.stringify(
        {
          mcpServers: {
            lapwing: {
              url: status.endpoint,
              ...(authHeader ? { headers: authHeader } : {}),
            },
          },
        },
        null,
        2
      ),
    },
    openclaw: {
      label: 'OpenClaw',
      hint: '~/.openclaw/openclaw.json',
      code: JSON.stringify(
        {
          mcp: {
            servers: {
              lapwing: {
                url: status.endpoint,
                transport: 'streamable-http',
                ...(authHeader ? { headers: authHeader } : {}),
              },
            },
          },
        },
        null,
        2
      ),
    },
    hermes: {
      label: 'Hermes',
      hint: '~/.hermes/config.yaml',
      code: status.has_api_key
        ? `mcp_servers:\n  lapwing:\n    url: "${status.endpoint}"\n    headers:\n      Authorization: "Bearer <YOUR_LAPWING_API_KEY>"`
        : `mcp_servers:\n  lapwing:\n    url: "${status.endpoint}"`,
    },
    cursor: {
      label: 'Cursor',
      hint: '.cursor/mcp.json',
      code: JSON.stringify(
        {
          mcpServers: {
            lapwing: {
              url: status.endpoint,
              ...(authHeader ? { headers: authHeader } : {}),
            },
          },
        },
        null,
        2
      ),
    },
    desktop: {
      label: 'Claude Desktop',
      hint: 'claude_desktop_config.json',
      code: JSON.stringify(
        {
          mcpServers: {
            lapwing: {
              type: 'http',
              url: status.endpoint,
              ...(authHeader ? { headers: authHeader } : {}),
            },
          },
        },
        null,
        2
      ),
    },
    stdio: {
      label: 'stdio (CLI)',
      hint: 'lapwing mcp',
      code: JSON.stringify(
        {
          mcpServers: {
            lapwing: {
              command: 'lapwing',
              args: status.has_api_key
                ? ['mcp', '--url', status.endpoint, '--api-key', '<YOUR_LAPWING_API_KEY>']
                : ['mcp', '--url', status.endpoint],
            },
          },
        },
        null,
        2
      ),
    },
  }

  const activeSnippet = snippets[snippetTab]

  return (
    <div className="space-y-4">
      {/* 3-step quick start so first-time users immediately know how MCP works */}
      <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
        <button
          type="button"
          onClick={() => onOpenProviders?.()}
          className="text-left rounded-2xl border border-slate-200/80 bg-panel hover:border-violet-300 p-4 transition-all cursor-pointer group"
        >
          <div className="flex items-center gap-2 text-xs font-bold text-label-slate-900">
            <span className="w-5 h-5 rounded-full bg-violet-100 text-label-violet-700 inline-flex items-center justify-center text-[10px] font-mono">1</span>
            <Layers className="w-3.5 h-3.5 text-label-violet-600" />
            <span>{t('multimodal.mcp_step1_title')}</span>
          </div>
          <p className="text-[11px] text-label-slate-500 mt-1.5 leading-relaxed">
            {t('multimodal.mcp_step1_desc')}
          </p>
        </button>

        <div className="rounded-2xl border border-slate-200/80 bg-panel p-4">
          <div className="flex items-center gap-2 text-xs font-bold text-label-slate-900">
            <span className="w-5 h-5 rounded-full bg-violet-100 text-label-violet-700 inline-flex items-center justify-center text-[10px] font-mono">2</span>
            <Terminal className="w-3.5 h-3.5 text-label-violet-600" />
            <span>{t('multimodal.mcp_step2_title')}</span>
          </div>
          <p className="text-[11px] text-label-slate-500 mt-1.5 leading-relaxed">
            {t('multimodal.mcp_step2_desc')}
          </p>
        </div>

        <button
          type="button"
          onClick={() => onOpenPlaygroundMCP?.()}
          className="text-left rounded-2xl border border-slate-200/80 bg-panel hover:border-violet-300 p-4 transition-all cursor-pointer"
        >
          <div className="flex items-center gap-2 text-xs font-bold text-label-slate-900">
            <span className="w-5 h-5 rounded-full bg-violet-100 text-label-violet-700 inline-flex items-center justify-center text-[10px] font-mono">3</span>
            <Sparkles className="w-3.5 h-3.5 text-label-violet-600" />
            <span>{t('multimodal.mcp_step3_title')}</span>
          </div>
          <p className="text-[11px] text-label-slate-500 mt-1.5 leading-relaxed">
            {t('multimodal.mcp_step3_desc')}
          </p>
        </button>
      </div>

      {/* Endpoint & One-click agent connection */}
      <div className="bg-panel rounded-2xl border border-slate-200/80 p-5 shadow-xs space-y-4">
        <div className="flex flex-col lg:flex-row lg:items-center justify-between gap-3">
          <div className="flex items-start gap-2.5">
            <div className="w-9 h-9 rounded-xl bg-violet-50 border border-violet-200/80 flex items-center justify-center shrink-0">
              <Plug className="w-4 h-4 text-violet-600" />
            </div>
            <div>
              <h3 className="text-sm font-bold text-label-slate-900">{t('multimodal.mcp_panel_title')}</h3>
              <p className="text-xs text-label-slate-500 mt-0.5">{t('multimodal.mcp_panel_desc')}</p>
            </div>
          </div>

          <div className="flex items-center gap-2 flex-wrap">
            <div className="flex items-center gap-2 px-3 py-1.5 rounded-xl bg-slate-50 border border-slate-200/80">
              <span className="w-2 h-2 rounded-full bg-emerald-500 shrink-0" />
              <code className="text-[11px] font-mono text-label-slate-800">{status.endpoint}</code>
              <button
                type="button"
                onClick={() => void handleCopy('endpoint', status.endpoint)}
                className="text-label-slate-500 hover:text-violet-600 cursor-pointer"
                title={t('common.copy')}
              >
                {copiedKey === 'endpoint' ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
              </button>
            </div>
            {onOpenPlaygroundMCP && (
              <button
                type="button"
                onClick={onOpenPlaygroundMCP}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-violet-200 bg-violet-50 text-label-violet-700 hover:bg-violet-100 text-xs font-semibold cursor-pointer"
              >
                <PlayCircle className="w-3.5 h-3.5" />
                <span>{t('multimodal.mcp_open_debugger')}</span>
              </button>
            )}
          </div>
        </div>

        {status.has_api_key && (
          <div className="flex items-center gap-2 px-3 py-2 rounded-xl bg-amber-50/70 border border-amber-200/80 text-[11px] text-label-amber-800">
            <ShieldCheck className="w-4 h-4 shrink-0" />
            <span>{t('multimodal.mcp_auth_notice')}</span>
          </div>
        )}

        {!hideAgentCards && (
        <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
          {status.agents.map((ag) => (
            <div key={ag.id} className="rounded-xl border border-slate-200/80 bg-slate-50/50 p-3.5 flex flex-col justify-between gap-3">
              <div className="min-w-0">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-xs font-bold text-label-slate-900">{ag.name}</span>
                  <span
                    className={`px-2 py-0.5 rounded-full text-[10px] font-semibold border ${
                      ag.configured
                        ? 'bg-emerald-50 text-label-emerald-700 border-emerald-200'
                        : 'bg-slate-100 text-label-slate-500 border-slate-200'
                    }`}
                  >
                    {ag.configured ? t('multimodal.mcp_status_connected') : t('multimodal.mcp_status_disconnected')}
                  </span>
                </div>
                <p className="text-[10px] font-mono text-label-slate-400 truncate mt-1.5" title={ag.config_path}>
                  {ag.config_path}
                </p>
              </div>
              <button
                type="button"
                disabled={busyId === ag.id}
                onClick={() => void handleToggle(ag.id, ag.configured)}
                className={`w-full inline-flex items-center justify-center gap-1.5 py-2 rounded-lg text-[11px] font-semibold cursor-pointer transition-colors disabled:opacity-50 ${
                  ag.configured
                    ? 'border border-rose-200 bg-rose-50 text-label-rose-700 hover:bg-rose-100'
                    : 'bg-violet-600 text-white hover:bg-violet-700'
                }`}
              >
                {busyId === ag.id && <Loader2 className="w-3 h-3 animate-spin" />}
                {ag.configured ? t('multimodal.mcp_disconnect_btn') : t('multimodal.mcp_connect_btn')}
              </button>
            </div>
          ))}
        </div>
        )}
      </div>

      {/* Always-visible client config snippets */}
      <div className="bg-panel rounded-2xl border border-slate-200/80 p-5 shadow-xs space-y-3">
        <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
          <div>
            <h4 className="text-xs font-bold text-label-slate-900">{t('multimodal.mcp_snippets')}</h4>
            <p className="text-[11px] text-label-slate-500 mt-0.5 font-mono">{activeSnippet.hint}</p>
          </div>
          <div className="flex flex-wrap items-center gap-1 bg-slate-100 p-0.5 rounded-xl border border-slate-200/60">
            {(Object.keys(snippets) as SnippetKey[]).map((key) => (
              <button
                key={key}
                type="button"
                onClick={() => setSnippetTab(key)}
                className={`px-2.5 py-1 rounded-lg text-[11px] font-medium cursor-pointer transition-all ${
                  snippetTab === key
                    ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold'
                    : 'text-label-slate-500 hover:text-label-slate-800'
                }`}
              >
                {snippets[key].label}
              </button>
            ))}
          </div>
        </div>
        <div className="relative">
          <pre className="p-3.5 rounded-xl bg-slate-950 text-slate-100 text-[11px] font-mono overflow-x-auto leading-relaxed">
            {activeSnippet.code}
          </pre>
          <button
            type="button"
            onClick={() => void handleCopy(snippetTab, activeSnippet.code)}
            className="absolute top-2.5 right-2.5 inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-slate-800 hover:bg-slate-700 text-slate-100 text-[10px] font-medium cursor-pointer"
          >
            {copiedKey === snippetTab ? <Check className="w-3 h-3 text-emerald-400" /> : <Copy className="w-3 h-3" />}
            <span>{t('common.copy')}</span>
          </button>
        </div>
      </div>

      {/* Built-in MCP tools catalog */}
      <div className="bg-panel rounded-2xl border border-slate-200/80 p-5 shadow-xs space-y-3">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Wrench className="w-4 h-4 text-label-violet-600" />
            <h4 className="text-xs font-bold text-label-slate-900">
              {t('multimodal.mcp_tools_title')} ({status.tools.length})
            </h4>
          </div>
          <span className="text-[11px] text-label-slate-400">{t('multimodal.mcp_tools_subtitle')}</span>
        </div>
        <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-2.5">
          {status.tools.map((tool) => {
            const required = Array.isArray(tool.inputSchema?.required) ? (tool.inputSchema.required as string[]) : []
            return (
              <div
                key={tool.name}
                className="rounded-xl border border-slate-200/80 bg-slate-50/50 p-3 flex flex-col justify-between gap-2"
              >
                <div className="space-y-1">
                  <div className="flex items-center justify-between gap-2">
                    <code className="text-[11px] font-mono font-bold text-label-violet-700">{tool.name}</code>
                    {required.length > 0 && (
                      <span className="text-[9.5px] font-mono px-1.5 py-0.5 rounded bg-slate-200/70 text-label-slate-600">
                        req: {required.join(', ')}
                      </span>
                    )}
                  </div>
                  <p className="text-[11px] text-label-slate-600 leading-relaxed">{tool.description}</p>
                </div>
              </div>
            )
          })}
        </div>
      </div>
    </div>
  )
}
