"""Tests for scripts/prepare-release.sh and the release workflow's Verify step.

Each test builds a throwaway Git repository with a fixture compose.yaml,
docs/deployment.md and CHANGELOG.md, merges a few PRs after a v* tag and runs
the real script there. The Verify step is read from .github/workflows/release.yml
and run with a stub `gh`, so its pin, notes and CHANGELOG checks are exercised
as written. Run with: python3 scripts/test-prepare-release.py -v
"""
from pathlib import Path
import os
import shutil
import subprocess
import tempfile
import unittest

try:
    import yaml
except ImportError:  # PyYAML is preinstalled on GitHub's runners.
    yaml = None


ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / 'scripts/prepare-release.sh'
WORKFLOW = ROOT / '.github/workflows/release.yml'

COMPOSE = """services:
  platform:
    image: ${LOOPFORGE_IMAGE:-ghcr.io/goodloris/loopforge:0.14.0}
    environment:
      AGENTFLOW_BROWSER_IMAGE: ${AGENTFLOW_BROWSER_IMAGE:-ghcr.io/goodloris/loopforge:browser-0.14.0}
      AGENTFLOW_ISOLATED_IMAGE: ${LOOPFORGE_IMAGE:-ghcr.io/goodloris/loopforge:0.14.0}
"""
DEPLOYMENT = """# Deployment

All pull the GHCR release pinned there (currently `ghcr.io/goodloris/loopforge:0.14.0`). The pin matches.
"""
CHANGELOG_HEAD = """# Changelog

Platform releases use `vX.Y.Z` tags.

"""
CHANGELOG_014 = """## 0.14.0 — Preview egress switch

Released: 2026-12-17

It includes no new upstream sync: upstream commits after v0.4.5 ({sync}) are not included.

### Changes

- Something (#98).
"""


def git(cwd, *args, env=None):
    return subprocess.run(
        ['git', '-c', 'user.name=t', '-c', 'user.email=t@example.invalid', '-c', 'commit.gpgsign=false', *args],
        cwd=cwd, check=True, capture_output=True, text=True, env=env,
    ).stdout.strip()


class PrepareReleaseTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name) / 'repo'
        self.root.mkdir()
        (self.root / 'scripts').mkdir()
        shutil.copyfile(SCRIPT, self.root / 'scripts/prepare-release.sh')
        git(self.root, 'init', '-q', '-b', 'main')
        # Upstream: a sync point and three commits after it.
        (self.root / 'up.txt').write_text('0\n')
        git(self.root, 'add', 'up.txt')
        git(self.root, 'commit', '-q', '-m', 'upstream base')
        self.sync = git(self.root, 'rev-parse', '--short=8', 'HEAD')
        for i in range(3):
            (self.root / 'up.txt').write_text(f'{i + 1}\n')
            git(self.root, 'commit', '-q', '-am', f'upstream {i + 1}')
        git(self.root, 'update-ref', 'refs/remotes/upstream/main', 'HEAD')
        git(self.root, 'checkout', '-q', self.sync)
        git(self.root, 'checkout', '-q', '-b', 'fork')
        (self.root / 'compose.yaml').write_text(COMPOSE)
        (self.root / 'docs').mkdir()
        (self.root / 'docs/deployment.md').write_text(DEPLOYMENT)
        (self.root / 'CHANGELOG.md').write_text(CHANGELOG_HEAD + CHANGELOG_014.format(sync=self.sync))
        (self.root / 'migrations/postgres').mkdir(parents=True)
        (self.root / 'migrations/070_old.sql').write_text('SELECT 1;\n')
        git(self.root, 'add', '.')
        git(self.root, 'commit', '-q', '-m', 'chore(release): prepare v0.14.0')
        git(self.root, 'tag', 'v0.14.0')
        git(self.root, 'tag', 'local-v9.9.9')
        self.merge_pr(102, 'feat/a', 'feat(preview): add a thing', {'migrations/071_thing.sql': 'SELECT 1;\n', 'migrations/postgres/071_thing.sql': 'SELECT 1;\n'})
        (self.root / 'b.txt').write_text('b\n')
        git(self.root, 'add', 'b.txt')
        git(self.root, 'commit', '-q', '-m', 'fix(runs): squash-merged fix (#103)')
        self.merge_pr(104, 'release/v0.14.1', 'chore(release): prepare v0.14.1', {'c.txt': 'c\n'})
        git(self.root, 'commit', '-q', '--allow-empty', '-m', 'direct commit without a PR')

    def merge_pr(self, number, branch, title, files):
        git(self.root, 'checkout', '-q', '-b', branch)
        for name, content in files.items():
            (self.root / name).write_text(content)
            git(self.root, 'add', name)
        git(self.root, 'commit', '-q', '-m', title)
        git(self.root, 'checkout', '-q', 'fork')
        git(self.root, 'merge', '-q', '--no-ff', branch, '-m', f'Merge pull request #{number} from goodloris/{branch}\n\n{title}')

    def run_script(self, *args, check=True):
        env = dict(os.environ, LOOPFORGE_UPSTREAM_FETCH='0')
        result = subprocess.run(['bash', 'scripts/prepare-release.sh', *args], cwd=self.root, capture_output=True, text=True, env=env)
        if check and result.returncode != 0:
            self.fail(f'prepare-release.sh {args} failed:\n{result.stdout}\n{result.stderr}')
        return result

    def snapshot(self):
        return {p: (self.root / p).read_bytes() for p in ('compose.yaml', 'docs/deployment.md', 'CHANGELOG.md') if (self.root / p).exists()} | {
            str(p.relative_to(self.root)): p.read_bytes() for p in (self.root / 'docs').rglob('releases/*.md')
        }

    def test_pins_and_skeletons(self):
        self.run_script('0.15.0')
        compose = (self.root / 'compose.yaml').read_text()
        self.assertEqual(compose.count('ghcr.io/goodloris/loopforge:0.15.0}'), 2)
        self.assertIn('loopforge:browser-0.14.0}', compose, 'the browser sidecar pin is not a platform pin')
        self.assertIn('(currently `ghcr.io/goodloris/loopforge:0.15.0`)', (self.root / 'docs/deployment.md').read_text())

        changelog = (self.root / 'CHANGELOG.md').read_text()
        self.assertTrue(changelog.startswith(CHANGELOG_HEAD + '## 0.15.0 — TODO\n'), changelog[:300])
        section = changelog.split('## 0.15.0 — TODO', 1)[1].split('\n## 0.14.0', 1)[0]
        self.assertIn('merged after 0.14.0 (#102–#103)', section)
        self.assertIn('feat(preview): add a thing (#102)', section)
        self.assertIn('fix(runs): squash-merged fix (#103)', section)
        self.assertNotIn('#104', section, 'release PRs are left out')
        self.assertIn('`migrations/071_thing.sql`, `migrations/postgres/071_thing.sql`', section)
        self.assertNotIn('070_old.sql', section)
        self.assertIn(f'upstream commits after v0.4.5 ({self.sync}) are not included (TODO: 3 upstream commits', section)
        self.assertIn('docs/deployment.md#backing-up-before-an-upgrade', section)
        self.assertIn('docs/deployment.md#rolling-back', section)
        self.assertNotIn('pg_dump', section)

        notes = (self.root / 'docs/releases/v0.15.0.md').read_text()
        self.assertIn('[#102](https://github.com/goodloris/LoopForge/pull/102)', notes)
        self.assertIn('/blob/v0.15.0/docs/deployment.md#backing-up-before-an-upgrade', notes)
        self.assertIn('/blob/v0.15.0/docs/deployment.md#rolling-back', notes)
        self.assertIn('`<old-version>` 换成 `0.14.0`', notes)
        self.assertIn('上游在它之后有 3 个提交没有包含', notes)
        self.assertNotIn('pg_dump', notes)
        self.assertNotIn('mysqldump', notes)

    def test_rerun_changes_nothing(self):
        self.run_script('0.15.0')
        (self.root / 'docs/releases/v0.15.0.md').write_text('edited\n')
        before = self.snapshot()
        self.run_script('0.15.0')
        self.assertEqual(self.snapshot(), before)

    def test_next_version_repins(self):
        self.run_script('0.15.0')
        self.run_script('0.15.1-rc.1')
        self.assertEqual((self.root / 'compose.yaml').read_text().count('loopforge:0.15.1-rc.1}'), 2)
        self.assertIn('loopforge:0.15.1-rc.1`)', (self.root / 'docs/deployment.md').read_text())
        self.assertTrue((self.root / 'docs/releases/v0.15.1-rc.1.md').exists())

    def test_rejects_bad_versions(self):
        before = self.snapshot()
        for bad in ('v0.15.0', '0.15', '0.15.0.1', '0.15.0-', 'latest', ''):
            result = self.run_script(bad, check=False)
            self.assertNotEqual(result.returncode, 0, bad)
            self.assertIn('MAJOR.MINOR.PATCH', result.stderr, bad)
        self.assertNotEqual(self.run_script(check=False).returncode, 0)
        self.assertEqual(self.snapshot(), before)

    def test_missing_pin_fails(self):
        (self.root / 'compose.yaml').write_text(COMPOSE.replace('    image: ${LOOPFORGE_IMAGE:-ghcr.io/goodloris/loopforge:0.14.0}\n', '    image: custom\n'))
        result = self.run_script('0.15.0', check=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('expected 2', result.stderr)

    def test_unknown_upstream_is_todo(self):
        (self.root / 'CHANGELOG.md').write_text(CHANGELOG_HEAD + '## 0.14.0 — x\n\nNo upstream note.\n')
        self.run_script('0.15.0')
        self.assertIn('TODO: upstream sync state', (self.root / 'CHANGELOG.md').read_text())
        git(self.root, 'update-ref', '-d', 'refs/remotes/upstream/main')
        (self.root / 'CHANGELOG.md').write_text(CHANGELOG_HEAD + CHANGELOG_014.format(sync=self.sync))
        self.run_script('0.15.0')
        self.assertIn('TODO: count them', (self.root / 'CHANGELOG.md').read_text())


@unittest.skipIf(yaml is None, 'PyYAML is not installed')
class VerifyStepTests(unittest.TestCase):
    """Runs the release workflow's "Verify release tag" script."""

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name) / 'repo'
        (self.root / 'scripts').mkdir(parents=True)
        shutil.copyfile(SCRIPT, self.root / 'scripts/prepare-release.sh')
        (self.root / 'compose.yaml').write_text(COMPOSE)
        (self.root / 'docs').mkdir()
        (self.root / 'docs/deployment.md').write_text(DEPLOYMENT)
        (self.root / 'CHANGELOG.md').write_text(CHANGELOG_HEAD + CHANGELOG_014.format(sync='0c98b64a'))
        git(self.root, 'init', '-q', '-b', 'main')
        git(self.root, 'add', '.')
        git(self.root, 'commit', '-q', '-m', 'base')
        git(self.root, 'tag', 'v0.14.0')
        self.bin = Path(self.temp.name) / 'bin'
        self.bin.mkdir()
        self.set_release_exists(False)
        workflow = yaml.safe_load(WORKFLOW.read_text())
        steps = workflow['jobs']['verify']['steps']
        self.verify = next(s for s in steps if s.get('name') == 'Verify release tag')['run']

    def set_release_exists(self, exists):
        gh = self.bin / 'gh'
        gh.write_text('#!/bin/sh\n[ "$1 $2" = "release view" ] && exit %d\nexit 0\n' % (0 if exists else 1))
        gh.chmod(0o755)

    def prepare(self, version, fill=True):
        subprocess.run(['bash', 'scripts/prepare-release.sh', version], cwd=self.root, check=True, capture_output=True,
                       env=dict(os.environ, LOOPFORGE_UPSTREAM_FETCH='0'))
        if fill:
            for path in (self.root / 'CHANGELOG.md', self.root / f'docs/releases/v{version}.md'):
                path.write_text(path.read_text().replace('TODO', 'Done'))

    def commit_and_tag(self, tag):
        git(self.root, 'add', '-A')
        git(self.root, 'commit', '-q', '--allow-empty', '-m', f'chore(release): prepare {tag}')
        git(self.root, 'tag', '-f', tag)
        git(self.root, 'update-ref', 'refs/remotes/origin/main', 'HEAD')

    def run_verify(self, tag):
        output = Path(self.temp.name) / 'output'
        output.write_text('')
        env = dict(os.environ, PATH=f'{self.bin}:{os.environ["PATH"]}', TAG=tag, GH_TOKEN='x',
                   GITHUB_REPOSITORY='goodloris/LoopForge', GITHUB_OUTPUT=str(output))
        result = subprocess.run(['bash', '-e', '-o', 'pipefail', '-c', self.verify], cwd=self.root, capture_output=True, text=True, env=env)
        outputs = dict(line.split('=', 1) for line in output.read_text().splitlines() if '=' in line)
        return result, outputs

    def test_prepared_release_passes(self):
        self.prepare('0.15.0')
        self.commit_and_tag('v0.15.0')
        result, outputs = self.run_verify('v0.15.0')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(outputs['version'], '0.15.0')
        self.assertEqual(outputs['prerelease'], 'false')
        self.assertEqual(outputs['release_exists'], 'false')
        self.assertEqual(outputs['image'], 'ghcr.io/goodloris/loopforge')
        self.assertEqual((outputs['latest'], outputs['minor']), ('true', 'true'))

    def test_prerelease(self):
        self.prepare('0.15.0-rc.1')
        self.commit_and_tag('v0.15.0-rc.1')
        result, outputs = self.run_verify('v0.15.0-rc.1')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(outputs['prerelease'], 'true')
        self.assertEqual((outputs['latest'], outputs['minor']), ('false', 'false'))

    def test_republishing_an_older_tag_keeps_latest_and_minor(self):
        self.prepare('0.15.0')
        self.commit_and_tag('v0.15.0')
        git(self.root, 'tag', 'v0.15.1', 'HEAD')
        git(self.root, 'tag', 'v0.16.0-rc.1', 'HEAD')
        self.set_release_exists(True)
        result, outputs = self.run_verify('v0.15.0')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((outputs['latest'], outputs['minor']), ('false', 'false'))
        git(self.root, 'tag', '-d', 'v0.15.1')
        git(self.root, 'tag', 'v0.16.0', 'HEAD')
        result, outputs = self.run_verify('v0.15.0')
        self.assertEqual((outputs['latest'], outputs['minor']), ('false', 'true'))

    def test_unfilled_skeleton_fails(self):
        self.prepare('0.15.0', fill=False)
        self.commit_and_tag('v0.15.0')
        result, _ = self.run_verify('v0.15.0')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('docs/releases/v0.15.0.md still contains TODO', result.stderr)

    def test_changelog_todo_fails(self):
        self.prepare('0.15.0')
        changelog = self.root / 'CHANGELOG.md'
        changelog.write_text(changelog.read_text().replace('## 0.15.0 — Done', '## 0.15.0 — TODO'))
        self.commit_and_tag('v0.15.0')
        result, _ = self.run_verify('v0.15.0')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('CHANGELOG.md section for 0.15.0 still contains TODO', result.stderr)

    def test_missing_notes_fails(self):
        self.prepare('0.15.0')
        (self.root / 'docs/releases/v0.15.0.md').unlink()
        self.commit_and_tag('v0.15.0')
        result, _ = self.run_verify('v0.15.0')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('docs/releases/v0.15.0.md is missing', result.stderr)

    def test_existing_release_needs_no_notes(self):
        self.commit_and_tag('v0.14.0')
        self.set_release_exists(True)
        result, outputs = self.run_verify('v0.14.0')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(outputs['release_exists'], 'true')

    def test_stale_deployment_pin_fails(self):
        self.prepare('0.15.0')
        deployment = self.root / 'docs/deployment.md'
        deployment.write_text(DEPLOYMENT)
        self.commit_and_tag('v0.15.0')
        result, _ = self.run_verify('v0.15.0')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('docs/deployment.md must say the pin is currently', result.stderr)

    def test_stale_compose_pin_fails(self):
        self.prepare('0.15.0')
        (self.root / 'compose.yaml').write_text(COMPOSE)
        self.commit_and_tag('v0.15.0')
        result, _ = self.run_verify('v0.15.0')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('compose.yaml must pin loopforge:0.15.0', result.stderr)

    def test_tag_off_main_fails(self):
        self.prepare('0.15.0')
        self.commit_and_tag('v0.15.0')
        git(self.root, 'update-ref', 'refs/remotes/origin/main', 'HEAD~1')
        result, _ = self.run_verify('v0.15.0')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('is not on main', result.stderr)

    def test_bad_tag_fails(self):
        result, _ = self.run_verify('0.15.0')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('vMAJOR.MINOR.PATCH', result.stderr)


@unittest.skipIf(yaml is None or shutil.which('jq') is None, 'PyYAML or jq is not installed')
class WaitForCITests(unittest.TestCase):
    """Runs the wait-ci script against a stub `gh` that answers from a list of
    `gh run list` JSON responses, applying the script's own --jq filter."""

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.dir = Path(self.temp.name)
        self.bin = self.dir / 'bin'
        self.bin.mkdir()
        (self.bin / 'sleep').write_text('#!/bin/sh\nexit 0\n')
        (self.bin / 'sleep').chmod(0o755)
        (self.bin / 'gh').write_text(
            '#!/usr/bin/env bash\n'
            'n=$(cat "$STUB_DIR/calls" 2>/dev/null || echo 0); echo $((n + 1)) > "$STUB_DIR/calls"\n'
            'file="$STUB_DIR/response-$n.json"; [[ -f "$file" ]] || file="$STUB_DIR/response-last.json"\n'
            'while [[ $# -gt 0 ]]; do [[ "$1" == --jq ]] && { jq -r "$2" "$file"; exit; }; shift; done\n'
            'exit 1\n')
        (self.bin / 'gh').chmod(0o755)
        workflow = yaml.safe_load(WORKFLOW.read_text())
        self.script = workflow['jobs']['wait-ci']['steps'][0]['run']
        self.assertNotIn('${{', self.script)

    def run_wait(self, responses):
        for i, response in enumerate(responses):
            (self.dir / f'response-{i}.json').write_text(response)
        (self.dir / 'response-last.json').write_text(responses[-1])
        env = dict(os.environ, PATH=f'{self.bin}:{os.environ["PATH"]}', STUB_DIR=str(self.dir), COMMIT='abc123',
                   TAG='v0.15.0', GH_TOKEN='x', GITHUB_REPOSITORY='goodloris/LoopForge', GITHUB_SERVER_URL='https://github.com')
        result = subprocess.run(['bash', '-e', '-o', 'pipefail', '-c', self.script], capture_output=True, text=True, env=env, timeout=30)
        calls = int((self.dir / 'calls').read_text())
        return result, calls

    @staticmethod
    def run_json(*runs):
        import json
        return json.dumps([{'databaseId': i, 'event': event, 'status': status, 'conclusion': conclusion, 'createdAt': created}
                           for i, (event, status, conclusion, created) in enumerate(runs, 1)])

    def test_waits_until_success(self):
        result, calls = self.run_wait([
            '[]',
            self.run_json(('pull_request', 'completed', 'success', '2026-12-17T01:00:00Z')),
            self.run_json(('push', 'queued', '', '2026-12-17T02:00:00Z')),
            self.run_json(('push', 'in_progress', '', '2026-12-17T02:00:00Z')),
            self.run_json(('push', 'completed', 'success', '2026-12-17T02:00:00Z')),
        ])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls, 5)
        self.assertIn('No platform push run', result.stdout)
        self.assertIn('passed on abc123', result.stdout)

    def test_failure_stops_immediately(self):
        for conclusion in ('failure', 'cancelled', 'timed_out', 'startup_failure'):
            (self.dir / 'calls').unlink(missing_ok=True)
            result, calls = self.run_wait([
                self.run_json(('push', 'in_progress', '', '2026-12-17T02:00:00Z')),
                self.run_json(('push', 'completed', conclusion, '2026-12-17T02:00:00Z')),
            ])
            self.assertEqual(result.returncode, 1, conclusion)
            self.assertEqual(calls, 2, conclusion)
            self.assertIn(f'conclusion: {conclusion}', result.stderr)

    def test_latest_push_run_counts(self):
        result, _ = self.run_wait([self.run_json(
            ('push', 'completed', 'failure', '2026-12-17T01:00:00Z'),
            ('push', 'completed', 'success', '2026-12-17T03:00:00Z'),
            ('pull_request', 'completed', 'failure', '2026-12-17T04:00:00Z'),
        )])
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_gh_errors_are_retried(self):
        result, calls = self.run_wait(['not json', self.run_json(('push', 'completed', 'success', '2026-12-17T02:00:00Z'))])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls, 2)


class RepositoryFilesTests(unittest.TestCase):
    """The checked-in pins agree, as the Verify step requires for a tag."""

    def test_compose_and_deployment_pins_agree(self):
        import re
        compose = (ROOT / 'compose.yaml').read_text()
        pins = set(re.findall(r'ghcr\.io/[^/:}]+/loopforge:([0-9][0-9A-Za-z.-]*)\}', compose))
        self.assertEqual(len(pins), 1, pins)
        self.assertEqual(len(re.findall(r'ghcr\.io/[^/:}]+/loopforge:[0-9][0-9A-Za-z.-]*\}', compose)), 2)
        pin = pins.pop()
        self.assertIn(f'(currently `ghcr.io/goodloris/loopforge:{pin}`)', (ROOT / 'docs/deployment.md').read_text())


if __name__ == '__main__':
    unittest.main()
