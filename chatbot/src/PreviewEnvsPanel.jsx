import React, { useCallback, useEffect, useRef, useState } from "react";
import HarnessIcon from "./HarnessIcon";
import { api, sessionPath } from "./api.js";
import { demoEnvLive, demoEnvRetentionText } from "./demo-envs.js";
import "./preview-envs-panel.css";

// Compose preview environments of a conversation, called 演示环境 in the
// chat (demo-envs.js). Mirrors the run and
// requirement cards of the management pages (web/app/preview-envs.js): status,
// commit, branch, URL, the injected credential's access notes and
// member-visible values for project readers, open through a one-time ticket
// (or directly with public access), destroy.

export const PREVIEW_ENV_STATUS = {
  deploying: ["部署中", "info"],
  ready: ["可访问", "success"],
  failed: ["部署失败", "error"],
  destroying: ["销毁中", "warn"],
  destroyed: ["已销毁", "muted"],
};
const POLL_MS = 5000;
// Deploys stuck past the server's takeover window (deploy timeout + margin).
const DEPLOY_STALE_MS = 40 * 60 * 1000;

export function previewEnvDestroyLabel(env, now = Date.now()) {
  if (env.status === "ready" || env.status === "failed") return "销毁";
  if (env.status === "destroying" && env.lastError) return "重试销毁";
  if (env.status === "deploying" && now - Date.parse(env.updatedAt || "") > DEPLOY_STALE_MS) return "销毁";
  return "";
}

export const previewEnvsBusy = (items = []) =>
  items.some((env) => env.status === "deploying" || env.status === "destroying");

// previewEnvDirectURL is the link a ready environment opens at directly while
// public access is on; empty otherwise.
export function previewEnvDirectURL(env, publicAccess) {
  return publicAccess && env.status === "ready" && /^https?:\/\//.test(env.url || "") ? `${env.url}/` : "";
}

const MASK = "••••••••";

// SecretValue is a member-visible value: masked, with a copy button.
function SecretValue({ name, value }) {
  return (
    <>
      <code className="preview-env-secret" title={name}>
        {MASK}
      </code>
      <button type="button" className="preview-env-link" aria-label={`复制 ${name}`} onClick={() => navigator.clipboard?.writeText(value || "")}>
        复制
      </button>
    </>
  );
}

// PreviewEnvAccess is the project's access notes (with {{NAME}} values) or,
// without notes, the member-visible variables; null when nothing is shown.
export function PreviewEnvAccess({ access }) {
  if (!access) return null;
  const notes = access.notes || [];
  if (notes.length) {
    return (
      <div className="preview-env-notes">
        {notes.map((seg, i) => (seg.variable ? <SecretValue key={i} name={seg.variable} value={seg.value} /> : <span key={i}>{seg.text}</span>))}
      </div>
    );
  }
  const variables = access.variables || [];
  if (!variables.length) return null;
  return variables.map((v) => (
    <div key={v.name} className="preview-env-variable">
      <code>{v.name}</code> <SecretValue name={v.name} value={v.value} />
    </div>
  ));
}

function PreviewEnvCard({ env, retention, onChanged, readOnly, publicAccess }) {
  const [confirming, setConfirming] = useState(false);
  const [working, setWorking] = useState(false);
  const [error, setError] = useState("");
  const [label, tone] = PREVIEW_ENV_STATUS[env.status] || [env.status || "未知", "muted"];
  const live = demoEnvLive(env);
  const keep = live ? demoEnvRetentionText(retention) : "";
  const destroyLabel = readOnly ? "" : previewEnvDestroyLabel(env);
  const direct = previewEnvDirectURL(env, publicAccess);
  // The tab opens before the ticket request so popup blockers keep it.
  const open = async () => {
    setWorking(true);
    setError("");
    const tab = window.open("", "_blank");
    if (tab) tab.opener = null;
    try {
      const res = await api(`/api/preview-envs/${encodeURIComponent(env.id)}/ticket`, { method: "POST", body: "{}" });
      if (tab) tab.location.href = res.url;
      else window.open(res.url, "_blank", "noopener");
    } catch (reason) {
      tab?.close();
      setError(`打开演示环境失败：${reason.message}`);
    } finally {
      setWorking(false);
    }
  };
  const destroy = async () => {
    setWorking(true);
    setError("");
    try {
      await api(`/api/preview-envs/${encodeURIComponent(env.id)}`, { method: "DELETE" });
    } catch (reason) {
      setError(reason.message);
    } finally {
      setWorking(false);
      setConfirming(false);
      onChanged();
    }
  };
  return (
    <article className="preview-env-card" data-preview-env={env.id}>
      <header>
        <b>{env.repositoryId || "—"}</b>
        <span className="preview-env-badge" data-tone={tone}>
          {label}
        </span>
      </header>
      <dl>
        <dt>提交</dt>
        <dd>{env.sha ? <code title={env.sha}>{env.sha.slice(0, 8)}</code> : "—"}</dd>
        <dt>分支</dt>
        <dd>{env.branch || "—"}</dd>
        <dt>URL</dt>
        <dd>
          {!env.url || !live ? (
            "—"
          ) : direct ? (
            <>
              <a href={direct} target="_blank" rel="noopener noreferrer" title={env.url}>
                {env.url}
              </a>
              <button type="button" className="preview-env-link" aria-label="复制演示环境链接" onClick={() => navigator.clipboard?.writeText(direct)}>
                复制
              </button>
            </>
          ) : (
            <code title={env.url}>{env.url}</code>
          )}
        </dd>
        {env.credential ? (
          <>
            <dt>凭据</dt>
            <dd>
              {env.credential.deleted ? <span className="muted">已删除的凭据</span> : env.credential.name}
              {env.deployedByName ? <span className="muted"> · 由 {env.deployedByName} 部署</span> : null}
            </dd>
          </>
        ) : null}
        {keep ? (
          <>
            <dt>保留</dt>
            <dd>{keep}</dd>
          </>
        ) : null}
        {live && env.access ? (
          <>
            <dt>访问说明</dt>
            <dd>
              <PreviewEnvAccess access={env.access} />
            </dd>
          </>
        ) : null}
      </dl>
      {env.credentialStale && live ? <p className="preview-envs-notice">凭据已变更，重新部署后生效</p> : null}
      {env.lastError ? <p className="preview-env-error">{env.lastError}</p> : null}
      {error ? (
        <p className="preview-env-error" role="alert">
          {error}
        </p>
      ) : null}
      <div className="preview-env-actions">
        {env.status === "ready" && env.canOpen ? (
          <button type="button" className="preview-env-primary" disabled={working} onClick={open}>
            打开
          </button>
        ) : null}
        {destroyLabel ? (
          confirming ? (
            <>
              <button type="button" className="preview-env-danger" disabled={working} onClick={destroy}>
                确认销毁
              </button>
              <button type="button" className="preview-env-link" onClick={() => setConfirming(false)}>
                取消
              </button>
            </>
          ) : (
            <button type="button" className="preview-env-link" onClick={() => setConfirming(true)}>
              {destroyLabel}
            </button>
          )
        ) : null}
      </div>
    </article>
  );
}

// previewDeployBody is the deploy request: branches maps repository ids to
// the branch picked for each ambiguous repository.
export function previewDeployBody(branches) {
  const picked = Object.fromEntries(Object.entries(branches || {}).filter(([, branch]) => branch));
  return Object.keys(picked).length ? { branches: picked } : {};
}

// openProjectCredentials opens the management page's 凭据管理 for the
// project (the chat runs inside the Studio frame).
function openProjectCredentials(projectId) {
  if (window.parent !== window) {
    window.parent.postMessage({ type: "agentflow-chat-open-view", view: "projectCredentials", projectId }, location.origin);
  } else {
    window.open("/#/projectCredentials", "_blank", "noopener");
  }
}

// previewCredentialLabel is the toolbar text for the conversation's choice.
export function previewCredentialLabel(choice) {
  if (!choice) return "不注入凭据";
  if (choice.deleted) return "已删除的凭据";
  return choice.disabled ? `${choice.name}（已停用）` : choice.name;
}

// The picker's value for the conversation's choice: "" (each repository's
// default), "none" or a credential id.
const NONE = "none";
export function previewCredentialValue(mode, choice) {
  if (mode === "none") return NONE;
  if (mode === "credential" && choice?.id) return choice.id;
  return "";
}

// previewDefaultCredentialText lists the repository defaults, e.g.
// "shop-web：demo-login"; empty when no repository has one.
export function previewDefaultCredentialText(repositoryCredentials = []) {
  return repositoryCredentials.map((r) => `${r.repositoryName || r.repositoryId}：${previewCredentialLabel(r.credential)}`).join("，");
}

// previewModeLabel is the read-only text for the conversation's choice.
export function previewModeLabel(mode, choice, repositoryCredentials) {
  if (mode === "none") return "不注入凭据";
  if (mode === "credential") return previewCredentialLabel(choice);
  const defaults = previewDefaultCredentialText(repositoryCredentials);
  return defaults ? `仓库默认（${defaults}）` : "仓库默认（未设置）";
}

// PreviewCredentialPicker chooses the one project credential the
// conversation's previews inject. Only the conversation's creator may change
// it; Main Bot uses it but cannot change it.
function PreviewCredentialPicker({ sessionId, projectId, mode, choice, repositoryCredentials, canSelect, egressOff, onChanged }) {
  const [options, setOptions] = useState(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    if (!canSelect || !projectId) return undefined;
    let alive = true;
    api(`/api/projects/${encodeURIComponent(projectId)}/credentials`)
      .then((data) => alive && setOptions(data.credentials || []))
      .catch((reason) => alive && setError(`读取项目凭据失败：${reason.message}`));
    return () => {
      alive = false;
    };
  }, [canSelect, projectId]);
  if (!canSelect) {
    return mode ? <span className="preview-env-credential muted">凭据：{previewModeLabel(mode, choice, repositoryCredentials)}</span> : null;
  }
  const save = async (credentialId) => {
    setSaving(true);
    setError("");
    try {
      await api(`${sessionPath(sessionId)}/preview-credential`, { method: "PUT", body: JSON.stringify({ credentialId }) });
      onChanged();
    } catch (reason) {
      setError(reason.message);
    } finally {
      setSaving(false);
    }
  };
  const current = previewCredentialValue(mode, choice);
  const explicit = current && current !== NONE;
  const known = (options || []).some((c) => c.id === current);
  const defaults = previewDefaultCredentialText(repositoryCredentials);
  return (
    <div className="preview-env-credential">
      <label>
        <span>凭据</span>
        <select aria-label="演示环境凭据" value={current} disabled={saving || !options} onChange={(e) => save(e.target.value)}>
          <option value="">{defaults ? `仓库默认（${defaults}）` : "仓库默认（未设置）"}</option>
          <option value={NONE}>不注入凭据</option>
          {explicit && !known ? <option value={current}>{previewCredentialLabel(choice)}</option> : null}
          {(options || []).map((c) => (
            <option key={c.id} value={c.id} disabled={c.disabled}>
              {c.name}（{c.variables?.length || 0} 个变量{c.disabled ? "，已停用" : ""}）
            </option>
          ))}
        </select>
      </label>
      {options && !options.length ? (
        <button type="button" className="preview-env-link" onClick={() => openProjectCredentials(projectId)}>
          去凭据管理
        </button>
      ) : null}
      <p className="preview-envs-notice">
        只选择给演示环境准备的测试凭据：变量会进入演示环境的容器，分支里的代码能读到它们。
        {(explicit || (!current && defaults)) && egressOff ? " 演示主机关闭了出站，容器无法访问外部服务。" : ""}
      </p>
      {error ? (
        <p className="preview-env-error" role="alert">
          {error}
        </p>
      ) : null}
    </div>
  );
}

export default function PreviewEnvsPanel({ sessionId, projectId = "", workspaceRunId = "", readOnly = false }) {
  const [list, setList] = useState(null);
  const [deploying, setDeploying] = useState(false);
  const [notice, setNotice] = useState(null);
  // Pushed branches to choose from when the workspace does not settle it,
  // one entry per ambiguous repository, and the branch picked for each.
  const [choices, setChoices] = useState(null);
  const [picked, setPicked] = useState({});
  const alive = useRef(true);
  const load = useCallback(async () => {
    if (!sessionId) return;
    try {
      const data = await api(`${sessionPath(sessionId)}/preview-envs`);
      if (alive.current) setList(data);
    } catch (reason) {
      if (alive.current) setList({ error: reason.message });
    }
  }, [sessionId]);
  useEffect(() => {
    alive.current = true;
    setList(null);
    setNotice(null);
    setChoices(null);
    load();
    return () => {
      alive.current = false;
    };
  }, [load]);
  const busy = previewEnvsBusy(list?.items);
  useEffect(() => {
    if (!busy) return undefined;
    const timer = setInterval(load, POLL_MS);
    return () => clearInterval(timer);
  }, [busy, load]);
  const deploy = async (branches = null) => {
    setDeploying(true);
    setNotice(null);
    setChoices(null);
    setPicked({});
    try {
      const res = await api(`${sessionPath(sessionId)}/preview-envs`, { method: "POST", body: JSON.stringify(previewDeployBody(branches)) });
      const extra = [...(res.skipped || []), ...(res.errors || [])];
      setNotice({ tone: "ok", text: `已开始部署 ${res.items?.length || 0} 个演示环境，通常需要 2–7 分钟。${extra.length ? extra.join("；") : ""}` });
    } catch (reason) {
      if (reason.data?.code === "branch_choice" && reason.data.choices?.length) {
        setChoices(reason.data.choices);
      } else {
        setNotice({ tone: "error", text: reason.message });
      }
    } finally {
      setDeploying(false);
      load();
    }
  };
  const choiceList = (choices || []).filter((c) => c.branches?.length);
  const allPicked = choiceList.length > 0 && choiceList.every((c) => picked[c.repositoryId]);
  const pick = (repositoryId, branch) => {
    const next = { ...picked, [repositoryId]: branch };
    setPicked(next);
    // One ambiguous repository: deploy on the click, as before.
    if (choiceList.length === 1) deploy(next);
  };
  const items = list?.items || [];
  const disabledReason = !workspaceRunId
    ? "本次会话还没有工作区"
    : list && list.enabled === false
      ? list.reason || "本实例未启用演示环境"
      : "";
  return (
    <div className="preview-envs-panel">
      <div className="preview-envs-toolbar">
        {readOnly ? null : (
          <button
            type="button"
            className="preview-env-primary"
            disabled={deploying || !!disabledReason}
            title={disabledReason || "把本次对话推送的工作分支部署成可在线访问的演示环境"}
            onClick={() => deploy()}
          >
            <HarnessIcon name="globe" size={14} />
            <span>{deploying ? "正在部署…" : "部署"}</span>
          </button>
        )}
        <button type="button" className="preview-env-link" aria-label="刷新演示环境" onClick={load}>
          <HarnessIcon name="refresh" size={14} />
        </button>
      </div>
      {list && !list.error && list.enabled !== false && projectId && !readOnly ? (
        <PreviewCredentialPicker
          sessionId={sessionId}
          projectId={projectId}
          mode={list.previewCredentialMode || ""}
          choice={list.previewCredential || null}
          repositoryCredentials={list.repositoryCredentials || []}
          canSelect={!!list.canSelectCredential}
          egressOff={!list.egress}
          onChanged={load}
        />
      ) : null}
      {choiceList.length ? (
        <div className="preview-envs-choice" role="group" aria-label="选择要部署的分支">
          <p className="preview-envs-notice">以下仓库有多个已推送分支，请为每个仓库选择要部署的分支：</p>
          {choiceList.map((c) => (
            <div key={c.repositoryId} className="preview-envs-choice-repo" role="radiogroup" aria-label={`${c.name} 要部署的分支`}>
              <span className="preview-envs-choice-name">{c.name}</span>
              <div className="preview-env-actions">
                {c.branches.map((branch) => (
                  <button
                    key={branch}
                    type="button"
                    role="radio"
                    aria-checked={picked[c.repositoryId] === branch}
                    className={`preview-env-link${picked[c.repositoryId] === branch ? " is-picked" : ""}`}
                    disabled={deploying}
                    onClick={() => pick(c.repositoryId, branch)}
                  >
                    <code>{branch}</code>
                  </button>
                ))}
              </div>
            </div>
          ))}
          <div className="preview-env-actions">
            {choiceList.length > 1 ? (
              <button type="button" className="preview-env-primary" disabled={deploying || !allPicked} onClick={() => deploy(picked)}>
                部署所选分支
              </button>
            ) : null}
            <button
              type="button"
              className="preview-env-link"
              onClick={() => {
                setChoices(null);
                setPicked({});
              }}
            >
              取消
            </button>
          </div>
        </div>
      ) : null}
      {notice ? (
        <p className={`preview-envs-notice is-${notice.tone}`} role={notice.tone === "error" ? "alert" : "status"}>
          {notice.text}
        </p>
      ) : null}
      {!list ? (
        <p className="preview-envs-empty">正在读取演示环境…</p>
      ) : list.error ? (
        <p className="preview-envs-empty" role="alert">
          演示环境加载失败：{list.error}
        </p>
      ) : !items.length ? (
        <p className="preview-envs-empty">
          {disabledReason ||
            "还没有演示环境。让助手提交并推送工作分支后点「部署」，含 .loopool/preview/compose.yaml 的仓库会在这里出现一个环境。"}
        </p>
      ) : (
        <div className="preview-env-list">
          {items.map((env) => (
            <PreviewEnvCard key={env.id} env={env} retention={list.retention?.[env.id]} onChanged={load} readOnly={readOnly} publicAccess={!!list.public} />
          ))}
        </div>
      )}
    </div>
  );
}
