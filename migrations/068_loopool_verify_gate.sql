-- 068: the 测试验证 command gate of the built-in code LOOPs reads
-- .loopool/verify, and still .loopforge/verify when a target branch has only
-- the pre-rename file. Also rewrites the gate name, the 开发实现/测试验证
-- prompts and the LOOP descriptions to say .loopool/verify.
--
-- Templates (generic_templates) and project roles copied from them (agents)
-- are rewritten field by field, only while a field still holds the shipped
-- 038 text; edited gates, prompts and descriptions are left alone (a copied
-- gate is relabelled only when it runs the rewritten command). The gate
-- keeps its id loopforge-verify. Repositories with only .loopforge/verify
-- behave as before, so scripts/install-schema-extensions.sh replays this
-- script on install and ./start.sh pull; running it again changes nothing.
-- New installs get the same text from migrations/seed.
-- PostgreSQL: migrations/postgres/068_loopool_verify_gate.sql.
SET NAMES utf8mb4;
START TRANSACTION;
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Workflow.description', '后端需求从需求定型到独立评审与交付。仓库目标分支有 .loopool/verify 时，测试按它的退出码把关，未通过打回开发实现；没有时测试结论由 Agent 判定。'), updated_at = UTC_TIMESTAMP()
WHERE id = 'generic-backend-delivery'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Workflow.description')) = '后端需求从需求定型到独立评审与交付。仓库目标分支有 .loopforge/verify 时，测试按它的退出码把关，未通过打回开发实现；没有时测试结论由 Agent 判定。';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Agents[2].prompt', '工作领域：后端服务、数据与 API。依据 requirement.md 和 design.md 实现需求，保持范围最小；执行适用验证，记录实现、改动和验证到 implementation.md。仓库目标分支有 .loopool/verify 时，完成前在仓库目录运行它并让退出码为 0：测试验证节点按它的退出码判定，不为 0 会打回本节点。被打回时先读上一轮反馈里的命令输出并据此修复。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}'), updated_at = UTC_TIMESTAMP()
WHERE id = 'generic-backend-delivery'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Agents[2].prompt')) = '工作领域：后端服务、数据与 API。依据 requirement.md 和 design.md 实现需求，保持范围最小；执行适用验证，记录实现、改动和验证到 implementation.md。仓库目标分支有 .loopforge/verify 时，完成前在仓库目录运行它并让退出码为 0：测试验证节点按它的退出码判定，不为 0 会打回本节点。被打回时先读上一轮反馈里的命令输出并据此修复。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Agents[4].prompt', '工作领域：后端服务、数据与 API。根据验收标准执行项目真实测试、构建及必要端到端场景。必要时修复问题并复测。将命令、退出码、结果、未验证范围写到 test-report.md。无法实际运行项目测试（例如缺少测试工具且无法安装）时，test-report.md 的结论必须写「未通过」并提交 fail 让本节点失败，不得用手工验证替代自动化测试。本节点提交 pass 后，平台在每个仓库运行目标分支上的 .loopool/verify，按退出码判定，不为 0 时打回开发实现；仓库没有这个文件时，在 test-report.md 写明「未配置验证命令（.loopool/verify），测试结论由 Agent 判定」。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}'), updated_at = UTC_TIMESTAMP()
WHERE id = 'generic-backend-delivery'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Agents[4].prompt')) = '工作领域：后端服务、数据与 API。根据验收标准执行项目真实测试、构建及必要端到端场景。必要时修复问题并复测。将命令、退出码、结果、未验证范围写到 test-report.md。无法实际运行项目测试（例如缺少测试工具且无法安装）时，test-report.md 的结论必须写「未通过」并提交 fail 让本节点失败，不得用手工验证替代自动化测试。本节点提交 pass 后，平台在每个仓库运行目标分支上的 .loopforge/verify，按退出码判定，不为 0 时打回开发实现；仓库没有这个文件时，在 test-report.md 写明「未配置验证命令（.loopforge/verify），测试结论由 Agent 判定」。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Agents[4].verification[0].name', '验证命令（.loopool/verify）'), updated_at = UTC_TIMESTAMP()
WHERE id = 'generic-backend-delivery'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Agents[4].verification[0].name')) = '验证命令（.loopforge/verify）';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Agents[4].verification[0].commands[0]', 'fail=0
found=0
tab="$(printf ''\\t'')"
script="$(mktemp)"
run_verify() {
  found=1
  printf ''$ %s（目录 %s）\\n'' "$2" "$1"
  case "$(head -n 1 "$3")" in
    ''#!''*) interp="$(head -n 1 "$3" | cut -c3-)" ;;
    *) interp=sh ;;
  esac
  (cd "$1" && $interp "$3" </dev/null)
  rc=$?
  printf ''exit=%s\\n'' "$rc"
  [ "$rc" = 0 ] || fail=1
}
while IFS="$tab" read -r d work base; do
  [ -n "$d" ] || continue
  file=.loopool/verify
  git -C "$d" cat-file -e "refs/remotes/origin/$base:$file" 2>/dev/null || file=.loopforge/verify
  if ! git -C "$d" cat-file -e "refs/remotes/origin/$base:$file" 2>/dev/null; then
    printf ''%s：目标分支 %s 上没有 .loopool/verify\\n'' "$d" "$base"
    continue
  fi
  if ! git -C "$d" show "refs/remotes/origin/$base:$file" > "$script"; then
    printf ''%s：读取 origin/%s:%s 失败\\n'' "$d" "$base" "$file"
    fail=1
    continue
  fi
  run_verify "$d" "origin/$base:$file" "$script"
done <<EOF
$AGENTFLOW_WORK_BRANCHES
EOF
if [ -z "$AGENTFLOW_WORK_BRANCHES" ]; then
  for file in .loopool/verify .loopforge/verify; do
    if [ -f "$file" ]; then
      cp "$file" "$script" && run_verify . "$file" "$script"
      break
    fi
  done
fi
rm -f "$script"
[ "$found" = 1 ] || printf ''未配置验证命令（.loopool/verify），测试结论由 Agent 判定\\n''
exit "$fail"'), updated_at = UTC_TIMESTAMP()
WHERE id = 'generic-backend-delivery'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Agents[4].verification[0].commands[0]')) = 'fail=0
found=0
tab="$(printf ''\\t'')"
script="$(mktemp)"
run_verify() {
  found=1
  printf ''$ %s（目录 %s）\\n'' "$2" "$1"
  case "$(head -n 1 "$3")" in
    ''#!''*) interp="$(head -n 1 "$3" | cut -c3-)" ;;
    *) interp=sh ;;
  esac
  (cd "$1" && $interp "$3" </dev/null)
  rc=$?
  printf ''exit=%s\\n'' "$rc"
  [ "$rc" = 0 ] || fail=1
}
while IFS="$tab" read -r d work base; do
  [ -n "$d" ] || continue
  if ! git -C "$d" cat-file -e "refs/remotes/origin/$base:.loopforge/verify" 2>/dev/null; then
    printf ''%s：目标分支 %s 上没有 .loopforge/verify\\n'' "$d" "$base"
    continue
  fi
  if ! git -C "$d" show "refs/remotes/origin/$base:.loopforge/verify" > "$script"; then
    printf ''%s：读取 origin/%s:.loopforge/verify 失败\\n'' "$d" "$base"
    fail=1
    continue
  fi
  run_verify "$d" "origin/$base:.loopforge/verify" "$script"
done <<EOF
$AGENTFLOW_WORK_BRANCHES
EOF
if [ -z "$AGENTFLOW_WORK_BRANCHES" ] && [ -f .loopforge/verify ]; then
  cp .loopforge/verify "$script" && run_verify . .loopforge/verify "$script"
fi
rm -f "$script"
[ "$found" = 1 ] || printf ''未配置验证命令（.loopforge/verify），测试结论由 Agent 判定\\n''
exit "$fail"';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Workflow.description', '前端需求从页面设计到交互与回归验证。仓库目标分支有 .loopool/verify 时，测试按它的退出码把关，未通过打回开发实现；没有时测试结论由 Agent 判定。'), updated_at = UTC_TIMESTAMP()
WHERE id = 'generic-frontend-delivery'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Workflow.description')) = '前端需求从页面设计到交互与回归验证。仓库目标分支有 .loopforge/verify 时，测试按它的退出码把关，未通过打回开发实现；没有时测试结论由 Agent 判定。';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Agents[2].prompt', '工作领域：前端页面、交互、可访问性与响应式。依据 requirement.md 和 design.md 实现需求，保持范围最小；执行适用验证，记录实现、改动和验证到 implementation.md。仓库目标分支有 .loopool/verify 时，完成前在仓库目录运行它并让退出码为 0：测试验证节点按它的退出码判定，不为 0 会打回本节点。被打回时先读上一轮反馈里的命令输出并据此修复。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}'), updated_at = UTC_TIMESTAMP()
WHERE id = 'generic-frontend-delivery'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Agents[2].prompt')) = '工作领域：前端页面、交互、可访问性与响应式。依据 requirement.md 和 design.md 实现需求，保持范围最小；执行适用验证，记录实现、改动和验证到 implementation.md。仓库目标分支有 .loopforge/verify 时，完成前在仓库目录运行它并让退出码为 0：测试验证节点按它的退出码判定，不为 0 会打回本节点。被打回时先读上一轮反馈里的命令输出并据此修复。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Agents[4].prompt', '工作领域：前端页面、交互、可访问性与响应式。根据验收标准执行项目真实测试、构建及必要端到端场景。必要时修复问题并复测。将命令、退出码、结果、未验证范围写到 test-report.md。无法实际运行项目测试（例如缺少测试工具且无法安装）时，test-report.md 的结论必须写「未通过」并提交 fail 让本节点失败，不得用手工验证替代自动化测试。本节点提交 pass 后，平台在每个仓库运行目标分支上的 .loopool/verify，按退出码判定，不为 0 时打回开发实现；仓库没有这个文件时，在 test-report.md 写明「未配置验证命令（.loopool/verify），测试结论由 Agent 判定」。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}'), updated_at = UTC_TIMESTAMP()
WHERE id = 'generic-frontend-delivery'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Agents[4].prompt')) = '工作领域：前端页面、交互、可访问性与响应式。根据验收标准执行项目真实测试、构建及必要端到端场景。必要时修复问题并复测。将命令、退出码、结果、未验证范围写到 test-report.md。无法实际运行项目测试（例如缺少测试工具且无法安装）时，test-report.md 的结论必须写「未通过」并提交 fail 让本节点失败，不得用手工验证替代自动化测试。本节点提交 pass 后，平台在每个仓库运行目标分支上的 .loopforge/verify，按退出码判定，不为 0 时打回开发实现；仓库没有这个文件时，在 test-report.md 写明「未配置验证命令（.loopforge/verify），测试结论由 Agent 判定」。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Agents[4].verification[0].name', '验证命令（.loopool/verify）'), updated_at = UTC_TIMESTAMP()
WHERE id = 'generic-frontend-delivery'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Agents[4].verification[0].name')) = '验证命令（.loopforge/verify）';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Agents[4].verification[0].commands[0]', 'fail=0
found=0
tab="$(printf ''\\t'')"
script="$(mktemp)"
run_verify() {
  found=1
  printf ''$ %s（目录 %s）\\n'' "$2" "$1"
  case "$(head -n 1 "$3")" in
    ''#!''*) interp="$(head -n 1 "$3" | cut -c3-)" ;;
    *) interp=sh ;;
  esac
  (cd "$1" && $interp "$3" </dev/null)
  rc=$?
  printf ''exit=%s\\n'' "$rc"
  [ "$rc" = 0 ] || fail=1
}
while IFS="$tab" read -r d work base; do
  [ -n "$d" ] || continue
  file=.loopool/verify
  git -C "$d" cat-file -e "refs/remotes/origin/$base:$file" 2>/dev/null || file=.loopforge/verify
  if ! git -C "$d" cat-file -e "refs/remotes/origin/$base:$file" 2>/dev/null; then
    printf ''%s：目标分支 %s 上没有 .loopool/verify\\n'' "$d" "$base"
    continue
  fi
  if ! git -C "$d" show "refs/remotes/origin/$base:$file" > "$script"; then
    printf ''%s：读取 origin/%s:%s 失败\\n'' "$d" "$base" "$file"
    fail=1
    continue
  fi
  run_verify "$d" "origin/$base:$file" "$script"
done <<EOF
$AGENTFLOW_WORK_BRANCHES
EOF
if [ -z "$AGENTFLOW_WORK_BRANCHES" ]; then
  for file in .loopool/verify .loopforge/verify; do
    if [ -f "$file" ]; then
      cp "$file" "$script" && run_verify . "$file" "$script"
      break
    fi
  done
fi
rm -f "$script"
[ "$found" = 1 ] || printf ''未配置验证命令（.loopool/verify），测试结论由 Agent 判定\\n''
exit "$fail"'), updated_at = UTC_TIMESTAMP()
WHERE id = 'generic-frontend-delivery'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Agents[4].verification[0].commands[0]')) = 'fail=0
found=0
tab="$(printf ''\\t'')"
script="$(mktemp)"
run_verify() {
  found=1
  printf ''$ %s（目录 %s）\\n'' "$2" "$1"
  case "$(head -n 1 "$3")" in
    ''#!''*) interp="$(head -n 1 "$3" | cut -c3-)" ;;
    *) interp=sh ;;
  esac
  (cd "$1" && $interp "$3" </dev/null)
  rc=$?
  printf ''exit=%s\\n'' "$rc"
  [ "$rc" = 0 ] || fail=1
}
while IFS="$tab" read -r d work base; do
  [ -n "$d" ] || continue
  if ! git -C "$d" cat-file -e "refs/remotes/origin/$base:.loopforge/verify" 2>/dev/null; then
    printf ''%s：目标分支 %s 上没有 .loopforge/verify\\n'' "$d" "$base"
    continue
  fi
  if ! git -C "$d" show "refs/remotes/origin/$base:.loopforge/verify" > "$script"; then
    printf ''%s：读取 origin/%s:.loopforge/verify 失败\\n'' "$d" "$base"
    fail=1
    continue
  fi
  run_verify "$d" "origin/$base:.loopforge/verify" "$script"
done <<EOF
$AGENTFLOW_WORK_BRANCHES
EOF
if [ -z "$AGENTFLOW_WORK_BRANCHES" ] && [ -f .loopforge/verify ]; then
  cp .loopforge/verify "$script" && run_verify . .loopforge/verify "$script"
fi
rm -f "$script"
[ "$found" = 1 ] || printf ''未配置验证命令（.loopforge/verify），测试结论由 Agent 判定\\n''
exit "$fail"';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Workflow.description', '先复现，再修复，独立评审并回归。仓库目标分支有 .loopool/verify 时，测试按它的退出码把关，未通过打回开发实现；没有时测试结论由 Agent 判定。'), updated_at = UTC_TIMESTAMP()
WHERE id = 'issue-fix-production'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Workflow.description')) = '先复现，再修复，独立评审并回归。仓库目标分支有 .loopforge/verify 时，测试按它的退出码把关，未通过打回开发实现；没有时测试结论由 Agent 判定。';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Agents[2].prompt', '工作领域：缺陷根因、复现与回归。依据 requirement.md 和 design.md 实现需求，保持范围最小；执行适用验证，记录实现、改动和验证到 implementation.md。仓库目标分支有 .loopool/verify 时，完成前在仓库目录运行它并让退出码为 0：测试验证节点按它的退出码判定，不为 0 会打回本节点。被打回时先读上一轮反馈里的命令输出并据此修复。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}'), updated_at = UTC_TIMESTAMP()
WHERE id = 'issue-fix-production'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Agents[2].prompt')) = '工作领域：缺陷根因、复现与回归。依据 requirement.md 和 design.md 实现需求，保持范围最小；执行适用验证，记录实现、改动和验证到 implementation.md。仓库目标分支有 .loopforge/verify 时，完成前在仓库目录运行它并让退出码为 0：测试验证节点按它的退出码判定，不为 0 会打回本节点。被打回时先读上一轮反馈里的命令输出并据此修复。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Agents[4].prompt', '工作领域：缺陷根因、复现与回归。根据验收标准执行项目真实测试、构建及必要端到端场景。必要时修复问题并复测。将命令、退出码、结果、未验证范围写到 test-report.md。无法实际运行项目测试（例如缺少测试工具且无法安装）时，test-report.md 的结论必须写「未通过」并提交 fail 让本节点失败，不得用手工验证替代自动化测试。本节点提交 pass 后，平台在每个仓库运行目标分支上的 .loopool/verify，按退出码判定，不为 0 时打回开发实现；仓库没有这个文件时，在 test-report.md 写明「未配置验证命令（.loopool/verify），测试结论由 Agent 判定」。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}'), updated_at = UTC_TIMESTAMP()
WHERE id = 'issue-fix-production'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Agents[4].prompt')) = '工作领域：缺陷根因、复现与回归。根据验收标准执行项目真实测试、构建及必要端到端场景。必要时修复问题并复测。将命令、退出码、结果、未验证范围写到 test-report.md。无法实际运行项目测试（例如缺少测试工具且无法安装）时，test-report.md 的结论必须写「未通过」并提交 fail 让本节点失败，不得用手工验证替代自动化测试。本节点提交 pass 后，平台在每个仓库运行目标分支上的 .loopforge/verify，按退出码判定，不为 0 时打回开发实现；仓库没有这个文件时，在 test-report.md 写明「未配置验证命令（.loopforge/verify），测试结论由 Agent 判定」。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Agents[4].verification[0].name', '验证命令（.loopool/verify）'), updated_at = UTC_TIMESTAMP()
WHERE id = 'issue-fix-production'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Agents[4].verification[0].name')) = '验证命令（.loopforge/verify）';
UPDATE generic_templates
SET payload = JSON_SET(payload, '$.Agents[4].verification[0].commands[0]', 'fail=0
found=0
tab="$(printf ''\\t'')"
script="$(mktemp)"
run_verify() {
  found=1
  printf ''$ %s（目录 %s）\\n'' "$2" "$1"
  case "$(head -n 1 "$3")" in
    ''#!''*) interp="$(head -n 1 "$3" | cut -c3-)" ;;
    *) interp=sh ;;
  esac
  (cd "$1" && $interp "$3" </dev/null)
  rc=$?
  printf ''exit=%s\\n'' "$rc"
  [ "$rc" = 0 ] || fail=1
}
while IFS="$tab" read -r d work base; do
  [ -n "$d" ] || continue
  file=.loopool/verify
  git -C "$d" cat-file -e "refs/remotes/origin/$base:$file" 2>/dev/null || file=.loopforge/verify
  if ! git -C "$d" cat-file -e "refs/remotes/origin/$base:$file" 2>/dev/null; then
    printf ''%s：目标分支 %s 上没有 .loopool/verify\\n'' "$d" "$base"
    continue
  fi
  if ! git -C "$d" show "refs/remotes/origin/$base:$file" > "$script"; then
    printf ''%s：读取 origin/%s:%s 失败\\n'' "$d" "$base" "$file"
    fail=1
    continue
  fi
  run_verify "$d" "origin/$base:$file" "$script"
done <<EOF
$AGENTFLOW_WORK_BRANCHES
EOF
if [ -z "$AGENTFLOW_WORK_BRANCHES" ]; then
  for file in .loopool/verify .loopforge/verify; do
    if [ -f "$file" ]; then
      cp "$file" "$script" && run_verify . "$file" "$script"
      break
    fi
  done
fi
rm -f "$script"
[ "$found" = 1 ] || printf ''未配置验证命令（.loopool/verify），测试结论由 Agent 判定\\n''
exit "$fail"'), updated_at = UTC_TIMESTAMP()
WHERE id = 'issue-fix-production'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.Agents[4].verification[0].commands[0]')) = 'fail=0
found=0
tab="$(printf ''\\t'')"
script="$(mktemp)"
run_verify() {
  found=1
  printf ''$ %s（目录 %s）\\n'' "$2" "$1"
  case "$(head -n 1 "$3")" in
    ''#!''*) interp="$(head -n 1 "$3" | cut -c3-)" ;;
    *) interp=sh ;;
  esac
  (cd "$1" && $interp "$3" </dev/null)
  rc=$?
  printf ''exit=%s\\n'' "$rc"
  [ "$rc" = 0 ] || fail=1
}
while IFS="$tab" read -r d work base; do
  [ -n "$d" ] || continue
  if ! git -C "$d" cat-file -e "refs/remotes/origin/$base:.loopforge/verify" 2>/dev/null; then
    printf ''%s：目标分支 %s 上没有 .loopforge/verify\\n'' "$d" "$base"
    continue
  fi
  if ! git -C "$d" show "refs/remotes/origin/$base:.loopforge/verify" > "$script"; then
    printf ''%s：读取 origin/%s:.loopforge/verify 失败\\n'' "$d" "$base"
    fail=1
    continue
  fi
  run_verify "$d" "origin/$base:.loopforge/verify" "$script"
done <<EOF
$AGENTFLOW_WORK_BRANCHES
EOF
if [ -z "$AGENTFLOW_WORK_BRANCHES" ] && [ -f .loopforge/verify ]; then
  cp .loopforge/verify "$script" && run_verify . .loopforge/verify "$script"
fi
rm -f "$script"
[ "$found" = 1 ] || printf ''未配置验证命令（.loopforge/verify），测试结论由 Agent 判定\\n''
exit "$fail"';
-- Project roles copied from the templates.
UPDATE agents
SET payload = JSON_SET(payload, '$.prompt', '工作领域：后端服务、数据与 API。依据 requirement.md 和 design.md 实现需求，保持范围最小；执行适用验证，记录实现、改动和验证到 implementation.md。仓库目标分支有 .loopool/verify 时，完成前在仓库目录运行它并让退出码为 0：测试验证节点按它的退出码判定，不为 0 会打回本节点。被打回时先读上一轮反馈里的命令输出并据此修复。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}'), updated_at = UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.prompt')) = '工作领域：后端服务、数据与 API。依据 requirement.md 和 design.md 实现需求，保持范围最小；执行适用验证，记录实现、改动和验证到 implementation.md。仓库目标分支有 .loopforge/verify 时，完成前在仓库目录运行它并让退出码为 0：测试验证节点按它的退出码判定，不为 0 会打回本节点。被打回时先读上一轮反馈里的命令输出并据此修复。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}';
UPDATE agents
SET payload = JSON_SET(payload, '$.prompt', '工作领域：后端服务、数据与 API。根据验收标准执行项目真实测试、构建及必要端到端场景。必要时修复问题并复测。将命令、退出码、结果、未验证范围写到 test-report.md。无法实际运行项目测试（例如缺少测试工具且无法安装）时，test-report.md 的结论必须写「未通过」并提交 fail 让本节点失败，不得用手工验证替代自动化测试。本节点提交 pass 后，平台在每个仓库运行目标分支上的 .loopool/verify，按退出码判定，不为 0 时打回开发实现；仓库没有这个文件时，在 test-report.md 写明「未配置验证命令（.loopool/verify），测试结论由 Agent 判定」。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}'), updated_at = UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.prompt')) = '工作领域：后端服务、数据与 API。根据验收标准执行项目真实测试、构建及必要端到端场景。必要时修复问题并复测。将命令、退出码、结果、未验证范围写到 test-report.md。无法实际运行项目测试（例如缺少测试工具且无法安装）时，test-report.md 的结论必须写「未通过」并提交 fail 让本节点失败，不得用手工验证替代自动化测试。本节点提交 pass 后，平台在每个仓库运行目标分支上的 .loopforge/verify，按退出码判定，不为 0 时打回开发实现；仓库没有这个文件时，在 test-report.md 写明「未配置验证命令（.loopforge/verify），测试结论由 Agent 判定」。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}';
UPDATE agents
SET payload = JSON_SET(payload, '$.prompt', '工作领域：前端页面、交互、可访问性与响应式。依据 requirement.md 和 design.md 实现需求，保持范围最小；执行适用验证，记录实现、改动和验证到 implementation.md。仓库目标分支有 .loopool/verify 时，完成前在仓库目录运行它并让退出码为 0：测试验证节点按它的退出码判定，不为 0 会打回本节点。被打回时先读上一轮反馈里的命令输出并据此修复。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}'), updated_at = UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.prompt')) = '工作领域：前端页面、交互、可访问性与响应式。依据 requirement.md 和 design.md 实现需求，保持范围最小；执行适用验证，记录实现、改动和验证到 implementation.md。仓库目标分支有 .loopforge/verify 时，完成前在仓库目录运行它并让退出码为 0：测试验证节点按它的退出码判定，不为 0 会打回本节点。被打回时先读上一轮反馈里的命令输出并据此修复。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}';
UPDATE agents
SET payload = JSON_SET(payload, '$.prompt', '工作领域：前端页面、交互、可访问性与响应式。根据验收标准执行项目真实测试、构建及必要端到端场景。必要时修复问题并复测。将命令、退出码、结果、未验证范围写到 test-report.md。无法实际运行项目测试（例如缺少测试工具且无法安装）时，test-report.md 的结论必须写「未通过」并提交 fail 让本节点失败，不得用手工验证替代自动化测试。本节点提交 pass 后，平台在每个仓库运行目标分支上的 .loopool/verify，按退出码判定，不为 0 时打回开发实现；仓库没有这个文件时，在 test-report.md 写明「未配置验证命令（.loopool/verify），测试结论由 Agent 判定」。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}'), updated_at = UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.prompt')) = '工作领域：前端页面、交互、可访问性与响应式。根据验收标准执行项目真实测试、构建及必要端到端场景。必要时修复问题并复测。将命令、退出码、结果、未验证范围写到 test-report.md。无法实际运行项目测试（例如缺少测试工具且无法安装）时，test-report.md 的结论必须写「未通过」并提交 fail 让本节点失败，不得用手工验证替代自动化测试。本节点提交 pass 后，平台在每个仓库运行目标分支上的 .loopforge/verify，按退出码判定，不为 0 时打回开发实现；仓库没有这个文件时，在 test-report.md 写明「未配置验证命令（.loopforge/verify），测试结论由 Agent 判定」。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}';
UPDATE agents
SET payload = JSON_SET(payload, '$.prompt', '工作领域：缺陷根因、复现与回归。依据 requirement.md 和 design.md 实现需求，保持范围最小；执行适用验证，记录实现、改动和验证到 implementation.md。仓库目标分支有 .loopool/verify 时，完成前在仓库目录运行它并让退出码为 0：测试验证节点按它的退出码判定，不为 0 会打回本节点。被打回时先读上一轮反馈里的命令输出并据此修复。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}'), updated_at = UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.prompt')) = '工作领域：缺陷根因、复现与回归。依据 requirement.md 和 design.md 实现需求，保持范围最小；执行适用验证，记录实现、改动和验证到 implementation.md。仓库目标分支有 .loopforge/verify 时，完成前在仓库目录运行它并让退出码为 0：测试验证节点按它的退出码判定，不为 0 会打回本节点。被打回时先读上一轮反馈里的命令输出并据此修复。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}';
UPDATE agents
SET payload = JSON_SET(payload, '$.prompt', '工作领域：缺陷根因、复现与回归。根据验收标准执行项目真实测试、构建及必要端到端场景。必要时修复问题并复测。将命令、退出码、结果、未验证范围写到 test-report.md。无法实际运行项目测试（例如缺少测试工具且无法安装）时，test-report.md 的结论必须写「未通过」并提交 fail 让本节点失败，不得用手工验证替代自动化测试。本节点提交 pass 后，平台在每个仓库运行目标分支上的 .loopool/verify，按退出码判定，不为 0 时打回开发实现；仓库没有这个文件时，在 test-report.md 写明「未配置验证命令（.loopool/verify），测试结论由 Agent 判定」。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}'), updated_at = UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.prompt')) = '工作领域：缺陷根因、复现与回归。根据验收标准执行项目真实测试、构建及必要端到端场景。必要时修复问题并复测。将命令、退出码、结果、未验证范围写到 test-report.md。无法实际运行项目测试（例如缺少测试工具且无法安装）时，test-report.md 的结论必须写「未通过」并提交 fail 让本节点失败，不得用手工验证替代自动化测试。本节点提交 pass 后，平台在每个仓库运行目标分支上的 .loopforge/verify，按退出码判定，不为 0 时打回开发实现；仓库没有这个文件时，在 test-report.md 写明「未配置验证命令（.loopforge/verify），测试结论由 Agent 判定」。

完成本节点约定的工作并交付产物。

### 输入

- 任务需求：{{input}}
- 仓库上下文：{{repository}}';
UPDATE agents
SET payload = JSON_SET(payload, '$.verification[0].commands[0]', 'fail=0
found=0
tab="$(printf ''\\t'')"
script="$(mktemp)"
run_verify() {
  found=1
  printf ''$ %s（目录 %s）\\n'' "$2" "$1"
  case "$(head -n 1 "$3")" in
    ''#!''*) interp="$(head -n 1 "$3" | cut -c3-)" ;;
    *) interp=sh ;;
  esac
  (cd "$1" && $interp "$3" </dev/null)
  rc=$?
  printf ''exit=%s\\n'' "$rc"
  [ "$rc" = 0 ] || fail=1
}
while IFS="$tab" read -r d work base; do
  [ -n "$d" ] || continue
  file=.loopool/verify
  git -C "$d" cat-file -e "refs/remotes/origin/$base:$file" 2>/dev/null || file=.loopforge/verify
  if ! git -C "$d" cat-file -e "refs/remotes/origin/$base:$file" 2>/dev/null; then
    printf ''%s：目标分支 %s 上没有 .loopool/verify\\n'' "$d" "$base"
    continue
  fi
  if ! git -C "$d" show "refs/remotes/origin/$base:$file" > "$script"; then
    printf ''%s：读取 origin/%s:%s 失败\\n'' "$d" "$base" "$file"
    fail=1
    continue
  fi
  run_verify "$d" "origin/$base:$file" "$script"
done <<EOF
$AGENTFLOW_WORK_BRANCHES
EOF
if [ -z "$AGENTFLOW_WORK_BRANCHES" ]; then
  for file in .loopool/verify .loopforge/verify; do
    if [ -f "$file" ]; then
      cp "$file" "$script" && run_verify . "$file" "$script"
      break
    fi
  done
fi
rm -f "$script"
[ "$found" = 1 ] || printf ''未配置验证命令（.loopool/verify），测试结论由 Agent 判定\\n''
exit "$fail"'), updated_at = UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.verification[0].id')) = 'loopforge-verify'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.verification[0].commands[0]')) = 'fail=0
found=0
tab="$(printf ''\\t'')"
script="$(mktemp)"
run_verify() {
  found=1
  printf ''$ %s（目录 %s）\\n'' "$2" "$1"
  case "$(head -n 1 "$3")" in
    ''#!''*) interp="$(head -n 1 "$3" | cut -c3-)" ;;
    *) interp=sh ;;
  esac
  (cd "$1" && $interp "$3" </dev/null)
  rc=$?
  printf ''exit=%s\\n'' "$rc"
  [ "$rc" = 0 ] || fail=1
}
while IFS="$tab" read -r d work base; do
  [ -n "$d" ] || continue
  if ! git -C "$d" cat-file -e "refs/remotes/origin/$base:.loopforge/verify" 2>/dev/null; then
    printf ''%s：目标分支 %s 上没有 .loopforge/verify\\n'' "$d" "$base"
    continue
  fi
  if ! git -C "$d" show "refs/remotes/origin/$base:.loopforge/verify" > "$script"; then
    printf ''%s：读取 origin/%s:.loopforge/verify 失败\\n'' "$d" "$base"
    fail=1
    continue
  fi
  run_verify "$d" "origin/$base:.loopforge/verify" "$script"
done <<EOF
$AGENTFLOW_WORK_BRANCHES
EOF
if [ -z "$AGENTFLOW_WORK_BRANCHES" ] && [ -f .loopforge/verify ]; then
  cp .loopforge/verify "$script" && run_verify . .loopforge/verify "$script"
fi
rm -f "$script"
[ "$found" = 1 ] || printf ''未配置验证命令（.loopforge/verify），测试结论由 Agent 判定\\n''
exit "$fail"';
UPDATE agents
SET payload = JSON_SET(payload, '$.verification[0].name', '验证命令（.loopool/verify）'), updated_at = UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.verification[0].id')) = 'loopforge-verify'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.verification[0].commands[0]')) = 'fail=0
found=0
tab="$(printf ''\\t'')"
script="$(mktemp)"
run_verify() {
  found=1
  printf ''$ %s（目录 %s）\\n'' "$2" "$1"
  case "$(head -n 1 "$3")" in
    ''#!''*) interp="$(head -n 1 "$3" | cut -c3-)" ;;
    *) interp=sh ;;
  esac
  (cd "$1" && $interp "$3" </dev/null)
  rc=$?
  printf ''exit=%s\\n'' "$rc"
  [ "$rc" = 0 ] || fail=1
}
while IFS="$tab" read -r d work base; do
  [ -n "$d" ] || continue
  file=.loopool/verify
  git -C "$d" cat-file -e "refs/remotes/origin/$base:$file" 2>/dev/null || file=.loopforge/verify
  if ! git -C "$d" cat-file -e "refs/remotes/origin/$base:$file" 2>/dev/null; then
    printf ''%s：目标分支 %s 上没有 .loopool/verify\\n'' "$d" "$base"
    continue
  fi
  if ! git -C "$d" show "refs/remotes/origin/$base:$file" > "$script"; then
    printf ''%s：读取 origin/%s:%s 失败\\n'' "$d" "$base" "$file"
    fail=1
    continue
  fi
  run_verify "$d" "origin/$base:$file" "$script"
done <<EOF
$AGENTFLOW_WORK_BRANCHES
EOF
if [ -z "$AGENTFLOW_WORK_BRANCHES" ]; then
  for file in .loopool/verify .loopforge/verify; do
    if [ -f "$file" ]; then
      cp "$file" "$script" && run_verify . "$file" "$script"
      break
    fi
  done
fi
rm -f "$script"
[ "$found" = 1 ] || printf ''未配置验证命令（.loopool/verify），测试结论由 Agent 判定\\n''
exit "$fail"'
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.verification[0].name')) = '验证命令（.loopforge/verify）';
COMMIT;
