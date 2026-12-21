import { api, sessionPath } from "./api.js";

// User-facing name: compose preview environments are called 演示环境 in the
// chat, since 预览 already names other previews (the browser preview, HTML
// artifacts). Code, API and tool names keep "preview".

// demoEnvLive reports whether an environment still runs (or is starting).
export const demoEnvLive = (env) => env.status !== "destroyed" && env.status !== "destroying";

// liveDemoEnvCount counts the conversation's running demo environments, which
// archiving or deleting the conversation tears down. A failed lookup counts
// none so the action is not blocked.
export async function liveDemoEnvCount(sessionId) {
  try {
    const data = await api(`${sessionPath(sessionId)}/preview-envs`);
    return (data.items || []).filter(demoEnvLive).length;
  } catch {
    return 0;
  }
}

function shortDate(value) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  const pad = (n) => String(n).padStart(2, "0");
  return `${date.getMonth() + 1} 月 ${date.getDate()} 日 ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

// demoEnvRetentionText says what removes an environment besides a manual
// teardown, from the list's retention rule (engine.PreviewRetention).
export function demoEnvRetentionText(retention) {
  switch (retention?.rule) {
    case "conversation":
      return "对话归档或删除前一直保留";
    case "conversation_ttl": {
      const at = retention.expiresAt ? shortDate(retention.expiresAt) : "";
      return at ? `${at} 自动销毁，重新部署会重新计时；对话归档或删除时也会销毁` : "部署完成后开始计时，到期自动销毁";
    }
    case "requirement":
      return "需求结束，或它的 MR 全部合并或关闭后销毁";
    case "manual":
      return "只能手动销毁";
    default:
      return "";
  }
}
