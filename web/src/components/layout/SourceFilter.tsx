import { Button } from "@/components/ui/button"
import { agentName, sourceKey, type SourceStatus } from "@/features/sessions/catalog"

interface Props {
  proxies: SourceStatus[]
  value: string
  onChange: (key: string) => void
}

export function SourceFilter({ proxies, value, onChange }: Props) {
  return (
    <div className="sources" role="group" aria-label="筛选会话来源">
      <div className="agents">
        {Object.entries({ "": "全部", codex: "Codex", dsh: "DSH" }).map(([agent, label]) => (
          <Button
            key={agent}
            variant="ghost"
            aria-pressed={agent === value}
            onClick={() => onChange(agent)}
          >
            {label}
          </Button>
        ))}
      </div>
      <div className="proxy-list">
        {!proxies.length && <p>尚未配置代理</p>}
        {proxies.map((proxy) => {
          const key = sourceKey(proxy)
          return (
            <Button
              key={key}
              variant="ghost"
              aria-pressed={value === key}
              onClick={() => onChange(value === key ? "" : key)}
              title={proxy.name + " · " + proxy.proxyId + " · " + agentName(proxy)}
            >
              <span className="truncate">{proxy.name}</span>
              <span>{agentName(proxy)}</span>
              <span className={proxy.online ? "online" : "offline"}>
                {proxy.online ? "在线" : "离线"}
              </span>
              {proxy.error && <small>{proxy.error}</small>}
              {proxy.projectError && proxy.error !== proxy.projectError && (
                <small>项目加载失败，{proxy.projectError}</small>
              )}
            </Button>
          )
        })}
      </div>
    </div>
  )
}
