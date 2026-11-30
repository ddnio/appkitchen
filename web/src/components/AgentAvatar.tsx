import { Bot, Code2, FileSearch, ShieldCheck } from "lucide-react";
import { TEAM_AGENTS, agentMeta } from "../utils/format";
import { Tooltip } from "./ui/Tooltip";

interface AgentAvatarProps {
  agent: string;
  size?: "sm" | "md";
  className?: string;
  title?: string;
}

function AgentGlyph({ agent, size }: { agent: string; size: "sm" | "md" }) {
  const iconCls = size === "sm" ? "h-3 w-3" : "h-3.5 w-3.5";
  switch (agent) {
    case "leader":
      return <Bot className={iconCls} strokeWidth={2.2} aria-hidden="true" />;
    case "planner":
      return <FileSearch className={iconCls} strokeWidth={2.2} aria-hidden="true" />;
    case "engineer":
      return <Code2 className={iconCls} strokeWidth={2.2} aria-hidden="true" />;
    case "verifier":
      return <ShieldCheck className={iconCls} strokeWidth={2.2} aria-hidden="true" />;
    default:
      return <Bot className={iconCls} strokeWidth={2.2} aria-hidden="true" />;
  }
}

export function AgentAvatar({ agent, size = "md", className = "", title }: AgentAvatarProps) {
  const profile = agentMeta(agent);
  const dim = size === "sm" ? "h-5 w-5" : "h-6 w-6";
  return (
    <span
      title={title}
      aria-hidden={title ? undefined : "true"}
      className={`inline-flex shrink-0 items-center justify-center rounded-full ${dim} ${profile.avatarBg} ${profile.avatarText} ring-1 ${profile.ringColor} ${className}`}
    >
      <AgentGlyph agent={agent} size={size} />
    </span>
  );
}

export function AgentAvatarStack({ activeAgent }: { activeAgent?: string | null }) {
  return (
    <div
      className="hidden items-center -space-x-1.5 sm:flex"
      role="group"
      aria-label="AI 协作团队成员"
    >
      {TEAM_AGENTS.map((member) => {
        const isActive = activeAgent === member.key;
        return (
          <Tooltip
            key={member.key}
            side="bottom"
            content={
              <div className="space-y-0.5 py-0.5">
                <div className="flex items-center gap-1.5">
                  <span className="font-medium text-[var(--color-text-primary)]">
                    {member.name}
                  </span>
                  <span className="rounded bg-[var(--color-surface-3)] px-1.5 py-0.2 text-[10px] text-[var(--color-text-secondary)]">
                    {member.role}
                  </span>
                  {isActive && (
                    <span className="ml-auto inline-flex items-center gap-1 text-[10px] text-emerald-400">
                      <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />
                      执行中
                    </span>
                  )}
                </div>
                <p className="text-[11px] leading-snug text-[var(--color-text-secondary)]">
                  {member.description}
                </p>
              </div>
            }
          >
            <button
              type="button"
              aria-label={`${member.name} · ${member.role}`}
              className={`relative rounded-full transition-transform duration-150 hover:z-10 hover:scale-110 focus-visible:z-10 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                isActive ? "z-10 ring-2 ring-[var(--color-accent)]" : ""
              }`}
            >
              <AgentAvatar
                agent={member.key}
                size="sm"
                className="ring-2 ring-[var(--color-surface-0)]"
              />
            </button>
          </Tooltip>
        );
      })}
    </div>
  );
}
