#!/usr/bin/env bash
# Prepare a platform release PR.
# Usage: scripts/prepare-release.sh X.Y.Z[-PRERELEASE]
#
# Pins loopforge:X.Y.Z in compose.yaml (platform image and
# AGENTFLOW_ISOLATED_IMAGE) and docs/deployment.md, inserts a `## X.Y.Z — TODO`
# skeleton at the top of CHANGELOG.md and writes docs/releases/vX.Y.Z.md, the
# GitHub Release body. The skeletons list the PRs merged since the previous
# v* tag, the migrations added since then and how far upstream has moved past
# the last sync point. Fill in every TODO before merging: the release workflow
# refuses notes that still contain one.
#
# Safe to rerun: the pins are rewritten in place, and an existing CHANGELOG
# section or notes file is left alone.
#
# LOOPFORGE_UPSTREAM_REF  upstream ref to count against (default upstream/main)
# LOOPFORGE_UPSTREAM_FETCH=0  do not fetch the upstream remote first
# The Markdown templates below quote code in backticks inside single quotes.
# shellcheck disable=SC2016
set -euo pipefail

usage() {
  echo "usage: $0 X.Y.Z[-PRERELEASE]" >&2
  exit 2
}

[[ $# -eq 1 ]] || usage
version="$1"
if [[ ! "${version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "prepare-release: '${version}' is not MAJOR.MINOR.PATCH[-PRERELEASE] (without the leading v)" >&2
  exit 2
fi
tag="v${version}"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${root}"
compose=compose.yaml
deployment=docs/deployment.md
changelog=CHANGELOG.md
notes="docs/releases/${tag}.md"
for file in "${compose}" "${deployment}" "${changelog}"; do
  [[ -f "${file}" ]] || { echo "prepare-release: ${file} not found in ${root}" >&2; exit 1; }
done

# GitHub repository for PR links, from origin; the fork is the default.
repo=goodloris/LoopForge
if origin="$(git remote get-url origin 2>/dev/null)" \
  && [[ "${origin}" =~ github\.com[:/]([^/]+/[^/]+)$ ]]; then
  repo="${BASH_REMATCH[1]%.git}"
fi

tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

# Rewrite with sed -E into a temporary file (BSD and GNU sed differ on -i).
rewrite() {
  local file="$1" expr="$2"
  sed -E "${expr}" "${file}" > "${tmp}/rewrite"
  if ! cmp -s "${tmp}/rewrite" "${file}"; then
    cat "${tmp}/rewrite" > "${file}"
  fi
}

# Pins. Only a tag starting with a digit matches, so browser-X.Y.Z stays.
rewrite "${compose}" "s#(ghcr\.io/[^/:}]+/loopforge:)[0-9][0-9A-Za-z.-]*\}#\1${version}}#g"
count="$(grep -cF "/loopforge:${version}}" "${compose}" || true)"
if [[ "${count}" != 2 ]]; then
  echo "prepare-release: expected 2 loopforge:${version} pins in ${compose} (platform image and AGENTFLOW_ISOLATED_IMAGE), found ${count}" >&2
  exit 1
fi
rewrite "${deployment}" "s#(\(currently \`ghcr\.io/[^/\`]+/loopforge:)[^\`]+\`\)#\1${version}\`)#"
count="$(grep -cF "/loopforge:${version}\`)" "${deployment}" || true)"
if [[ "${count}" != 1 ]]; then
  echo "prepare-release: expected 1 '(currently \`ghcr.io/<owner>/loopforge:${version}\`)' in ${deployment}, found ${count}" >&2
  exit 1
fi
echo "Pinned loopforge:${version} in ${compose} and ${deployment}"
image="$(grep -oE 'ghcr\.io/[^/:}]+/loopforge:' "${compose}" | head -n 1)"
image="${image%:}"

# Previous release: the newest v* tag reachable from HEAD, other than this one.
prev_tag="$(git tag --merged HEAD --list 'v[0-9]*' --sort=-v:refname | grep -vxF "${tag}" | head -n 1 || true)"
prev="${prev_tag#v}"

# PRs merged since the previous tag, oldest first: merge commits
# ("Merge pull request #NN from …", title on the first body line) and squash
# merges ("title (#NN)"). Release PRs (chore(release): …) are left out.
prs="${tmp}/prs"
: > "${prs}"
if [[ -n "${prev_tag}" ]]; then
  git log --first-parent --reverse --format='%s%x1f%b%x1e' "${prev_tag}..HEAD" \
    | awk 'BEGIN { RS = "\x1e"; FS = "\x1f" }
      {
        sub(/^\n+/, "", $1)
        subject = $1; body = $2
        if (match(subject, /^Merge pull request #[0-9]+/)) {
          n = substr(subject, 21, RLENGTH - 20)
          title = ""
          count = split(body, lines, "\n")
          for (i = 1; i <= count; i++) if (lines[i] ~ /[^ \t]/) { title = lines[i]; break }
          if (title == "") title = subject
          if (title !~ /^chore\(release\)/) printf "%s\t%s\n", n, title
        } else if (match(subject, /\(#[0-9]+\)$/)) {
          n = substr(subject, RSTART + 2, RLENGTH - 3)
          title = substr(subject, 1, RSTART - 1)
          sub(/[ \t]+$/, "", title)
          if (title !~ /^chore\(release\)/) printf "%s\t%s\n", n, title
        }
      }' > "${prs}"
fi
pr_range=""
if [[ -s "${prs}" ]]; then
  first="$(cut -f1 "${prs}" | sort -n | head -n 1)"
  last="$(cut -f1 "${prs}" | sort -n | tail -n 1)"
  if [[ "${first}" == "${last}" ]]; then pr_range=" (#${first})"; else pr_range=" (#${first}–#${last})"; fi
fi

# Migrations added since the previous tag.
migrations="${tmp}/migrations"
: > "${migrations}"
if [[ -n "${prev_tag}" ]]; then
  git diff --name-only --diff-filter=A "${prev_tag}" HEAD -- migrations | grep -E '\.sql$' > "${migrations}" || true
fi

# Upstream: the newest "upstream commits after vX (sha)" in CHANGELOG.md.
sync_tag=""
sync_sha=""
behind=""
if line="$(grep -oE 'upstream commits after v[0-9][0-9A-Za-z.-]* \([0-9a-f]{7,40}\)' "${changelog}" | head -n 1)" && [[ -n "${line}" ]]; then
  sync_tag="$(sed -E 's/^upstream commits after ([^ ]+) .*/\1/' <<< "${line}")"
  sync_sha="$(sed -E 's/.*\(([0-9a-f]+)\)$/\1/' <<< "${line}")"
  upstream_ref="${LOOPFORGE_UPSTREAM_REF:-upstream/main}"
  if [[ "${LOOPFORGE_UPSTREAM_FETCH:-1}" != 0 ]] && git remote get-url "${upstream_ref%%/*}" >/dev/null 2>&1; then
    git fetch --quiet "${upstream_ref%%/*}" 2>/dev/null || echo "prepare-release: could not fetch ${upstream_ref%%/*}; counting against the local ref" >&2
  fi
  if git rev-parse --verify --quiet "${sync_sha}^{commit}" >/dev/null \
    && git rev-parse --verify --quiet "${upstream_ref}^{commit}" >/dev/null; then
    behind="$(git rev-list --count "${sync_sha}..${upstream_ref}")"
  fi
fi
today="$(date -u +%F)"

if [[ -n "${prev}" ]]; then from="${prev}"; else from="TODO"; fi
if [[ -n "${sync_sha}" ]]; then
  if [[ -n "${behind}" ]]; then
    upstream_en="It includes no new upstream sync: upstream commits after ${sync_tag} (${sync_sha}) are not included (TODO: ${behind} upstream commits as of ${today}; rewrite this if the release syncs upstream)."
    upstream_zh="本版仍只同步到上游 ${sync_tag}（${sync_sha}）。截至 ${today}，上游在它之后有 ${behind} 个提交没有包含，留到下一次同步。TODO：本版同步了上游时改写这一条。"
  else
    upstream_en="It includes no new upstream sync: upstream commits after ${sync_tag} (${sync_sha}) are not included (TODO: count them; the upstream ref was not available)."
    upstream_zh="本版仍只同步到上游 ${sync_tag}（${sync_sha}）。TODO：上游在它之后有多少个提交没有包含（没有取到 upstream 引用）。"
  fi
else
  upstream_en="TODO: upstream sync state (no \"upstream commits after vX (sha)\" found in CHANGELOG.md)."
  upstream_zh="TODO：上游同步情况（CHANGELOG.md 里没有找到 \"upstream commits after vX (sha)\"）。"
fi

if [[ -s "${migrations}" ]]; then
  migration_en="TODO: say whether each new migration needs manual SQL or is applied by startup AutoMigrate or the seed replay: $(sed 's/.*/`&`/' "${migrations}" | paste -sd ' ' - | sed 's/ /, /g')."
  migration_zh="TODO：逐个说明新增迁移是否需要手动执行（还是由启动时的 AutoMigrate 或 seed 回放完成）：$(sed 's/.*/`&`/' "${migrations}" | paste -sd ' ' - | sed 's/ /、/g')。"
else
  migration_en="No migration was added since ${prev_tag:-the previous release}. TODO: confirm that no manual SQL and no new \`.env\` variable is needed."
  migration_zh="自 ${prev_tag:-上一版} 以来没有新增迁移。TODO：确认不需要手动执行 SQL，也不需要新增 \`.env\` 变量。"
fi

# CHANGELOG.md: insert the section above the newest one.
version_re="${version//./\\.}"
if grep -qE "^## ${version_re} — " "${changelog}"; then
  echo "${changelog} already has a ${version} section; left unchanged"
else
  section="${tmp}/section"
  {
    printf '## %s — TODO\n\n' "${version}"
    printf 'Released: TODO\n\n'
    printf 'This release contains the fork changes merged after %s%s. %s\n\n' "${from}" "${pr_range}" "${upstream_en}"
    printf '**Before you upgrade (from %s, PostgreSQL or MySQL)**. TODO: what to do first on older installations.\n\n' "${from}"
    printf -- '- **Back up the database and `.env` yourself** (see [Backing up before an upgrade](docs/deployment.md#backing-up-before-an-upgrade), `<old-version>` = `%s`). The upgrade writes no automatic dump, and rolling back needs one.\n\n' "${from}"
    printf '**Upgrading an existing installation (from %s)**:\n' "${from}"
    printf '1. `git fetch --tags && git checkout %s && ./start.sh pull`. It keeps the existing `.env`, pulls `%s:%s` and the browser sidecar `%s:browser-%s` and starts %s. %s\n' "${tag}" "${image}" "${version}" "${image}" "${version}" "${version}" "${migration_en}"
    printf '2. Execution machines: TODO.\n\n'
    printf '**Rolling back to %s**: keep the platform stopped, restore the dump taken before the upgrade and start v%s (see [Rolling back](docs/deployment.md#rolling-back)). Work done on %s after the dump is lost.\n\n' "${from}" "${from}" "${version}"
    printf '### Changes\n\n'
    if [[ -s "${prs}" ]]; then
      while IFS=$'\t' read -r n title; do
        printf -- '- TODO: %s (#%s).\n' "${title}" "${n}"
      done < "${prs}"
    else
      printf -- '- TODO\n'
    fi
    printf '\n'
  } > "${section}"
  awk -v section="${section}" '
    !done && /^## / { while ((getline line < section) > 0) print line; done = 1 }
    { print }
    END { if (!done) while ((getline line < section) > 0) print line }
  ' "${changelog}" > "${tmp}/changelog"
  cat "${tmp}/changelog" > "${changelog}"
  echo "Added the ${version} section to ${changelog}"
fi

# docs/releases/vX.Y.Z.md: the GitHub Release body (Chinese).
if [[ -e "${notes}" ]]; then
  echo "${notes} already exists; left unchanged"
else
  mkdir -p "$(dirname "${notes}")"
  blob="https://github.com/${repo}/blob/${tag}"
  {
    printf '从 %s 升级前，先**自己备份数据库和 `.env`**（本次升级不会自动备份，回滚要用）。然后执行 `git checkout %s && ./start.sh pull`。TODO：一段话说清升级要注意的事和本版最重要的变化。\n\n' "${from}" "${tag}"
    printf '## 本版要点\n\n'
    if [[ -s "${prs}" ]]; then
      while IFS=$'\t' read -r n title; do
        printf '### TODO：%s（[#%s](https://github.com/%s/pull/%s)）\n* TODO\n\n' "${title}" "${n}" "${repo}" "${n}"
      done < "${prs}"
    else
      printf '### TODO\n* TODO\n\n'
    fi
    printf '## 新安装\n```bash\ngit clone --branch %s https://github.com/%s.git\ncd %s\n./start.sh\n```\n' "${tag}" "${repo}" "${repo#*/}"
    printf '`ghcr.io` 下载慢时可以用 `MIRROR=ghcr.nju.edu.cn ./start.sh`（信任这个镜像站，下载结果会打上固定的镜像名）。用 `docker image inspect --format '"'"'{{index .RepoDigests 0}}'"'"' %s:%s` 核对 `@` 后面的 digest 和文末一致。\n\n' "${image}" "${version}"
    printf '## 升级已有安装（从 %s）\n\n' "${from}"
    printf '### 升级前\n'
    printf '1. **自己备份数据库和 `.env`。** 先停平台再备份，命令见 [docs/deployment.md 的 Backing up before an upgrade](%s/docs/deployment.md#backing-up-before-an-upgrade)，把 `<old-version>` 换成 `%s`（备份文件 `loopforge-%s.sql`）。\n\n' "${blob}" "${from}" "${from}"
    printf '### 升级\n```bash\ngit fetch --tags && git checkout %s && ./start.sh pull\n```\n' "${tag}"
    printf '这一条命令会依次：\n'
    printf '* 保留现有 `.env`，不生成新密钥；\n'
    printf '* 拉取 `%s:%s` 和浏览器 sidecar `%s:browser-%s`；\n' "${image}" "${version}" "${image}" "${version}"
    printf '* 启动 %s，`install-schema-extensions.sh` 回放 seed。\n\n' "${version}"
    printf '%s\n\n' "${migration_zh}"
    printf '### 执行机器\n* TODO\n\n'
    printf '### 回滚到 %s\n' "${from}"
    printf '保持平台停止，重建数据库，导入升级前的备份，再切回 v%s 启动。命令见 [docs/deployment.md 的 Rolling back](%s/docs/deployment.md#rolling-back)，把 `<old-version>` 换成 `%s`。备份之后在 %s 上产生的数据会丢失。\n\n' "${from}" "${blob}" "${from}" "${version}"
    printf '完整说明见 [CHANGELOG.md](%s/CHANGELOG.md) 和 [docs/deployment.md](%s/docs/deployment.md)。\n\n' "${blob}" "${blob}"
    printf '## 已知限制\n* %s\n' "${upstream_zh}"
  } > "${notes}"
  echo "Wrote ${notes}"
fi

if [[ -s "${prs}" ]]; then
  echo "PRs merged since ${prev_tag}:"
  sed 's/^/  #/' "${prs}"
fi
if [[ -s "${migrations}" ]]; then
  echo "Migrations added since ${prev_tag}:"
  sed 's/^/  /' "${migrations}"
fi
echo "Next: replace every TODO in ${changelog} (${version} section) and ${notes}."
