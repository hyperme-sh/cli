# Exercise registry version creation without any registry or Azure access.

import json
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
WORKFLOW = (ROOT / '.github/workflows/container.yml').read_text()
MIRROR = (ROOT / '.github/workflows/publish-azure-runtime.yml').read_text()


class ImagePublicationContract(unittest.TestCase):
    def test_publication_runs_only_for_main_push_without_channel_aliases(self):
        self.assertIn("branches: [main]", WORKFLOW)
        self.assertNotIn(':test', WORKFLOW)
        self.assertNotIn(':prod', WORKFLOW)
        self.assertIn('publish-version-image.sh', WORKFLOW)
        self.assertIn('ACR_NAME: ${{ vars.ACR_NAME }}', MIRROR)
        self.assertIn('server="$registry.azurecr.io"', MIRROR)
        self.assertIn('ACR_IMAGE="$server/hypermesh-cli" bash scripts/mirror-version-image.sh', MIRROR)
        self.assertNotIn('publish-test-container.sh', WORKFLOW)
        self.assertIn('ghcr.io/hyperme-sh/hypermesh-cli/runtime', WORKFLOW)
        self.assertIn('needs: [tag, publication, evidence]', WORKFLOW)
        self.assertNotIn('github.run_attempt > 1', WORKFLOW.split('recover', 1)[-1].split('setup-go', 1)[0])

    def test_release_line_allocation(self):
        select_tag = runpy.run_path(ROOT / 'scripts/allocate-test-tag.py')['select_tag']
        tags = ['v0.1.2', 'v0.1.9', 'v0.1.10', 'v0.2.20', 'v0.1.099']
        self.assertEqual(select_tag('0.1', tags, []), ('v0.1.11', True))
        self.assertEqual(select_tag('0.1', tags, ['v0.1.9']), ('v0.1.9', False))
        self.assertEqual(select_tag('0.3', tags, []), ('v0.3.0', True))
        with self.assertRaises(ValueError):
            select_tag('0.1.5', tags, [])

    def test_version_copy_distinguishes_missing_drift_and_provider_failure(self):
        script = (ROOT / 'scripts/mirror-version-image.sh').read_text()
        definitions = script[script.index('digest_of()'):script.index('[[ "$(digest_of "$source_ref:$version")"')]
        mock = r'''
docker() {
  case "$1 $2 $3" in
    'buildx imagetools inspect')
      [[ "$6" == '{{.Manifest.Digest}}' ]] || return 8
      if [[ -f "$CALLS" ]]; then printf '%s\n' "$DIGEST"; return; fi
      case "$STATUS" in
        exact) printf '%s\n' "$DIGEST";;
        drift) printf 'sha256:%064d\n' 2;;
        missing) printf 'ERROR: %s: not found\n' "$4" >&2; return 1;;
        unauthorized) printf 'ERROR: authentication required\n' >&2; return 1;;
      esac ;;
    'buildx imagetools create') printf '%s\n' "$*" > "$CALLS";;
    *) return 9;;
  esac
}
'''
        with tempfile.TemporaryDirectory() as temp:
            for status, success, copy in (
                    ('exact', True, False), ('drift', False, False),
                    ('missing', True, True), ('unauthorized', False, False)):
                with self.subTest(status=status):
                    calls = Path(temp) / status
                    result = subprocess.run(
                        ['bash', '-euo', 'pipefail', '-c',
                         mock + definitions + '\nensure_version "fixture.azurecr.io/hypermesh-cli:v1.2.3"'],
                        env={'STATUS': status, 'DIGEST': 'sha256:' + 'a' * 64,
                             'DOCKER_CONFIG': temp, 'digest': 'sha256:' + 'a' * 64,
                             'source_ref': 'ghcr.io/hyperme-sh/hypermesh-cli/runtime',
                             'CALLS': str(calls)},
                        capture_output=True, text=True, check=False,
                    )
                    self.assertEqual(result.returncode == 0, success, result.stderr)
                    self.assertEqual(calls.exists(), copy)

    def test_merge_keeps_records_separate_from_workflow_output(self):
        repo = 'hyperme-sh/hypermesh-cli/runtime'
        digest = 'sha256:' + 'a' * 64
        with tempfile.TemporaryDirectory() as inventory_dir:
            (Path(inventory_dir) / 'runtime').write_text(
                'matrix=' + json.dumps({'include': [{'repository': repo, 'digest': digest, 'tags': []}]}))
            with tempfile.TemporaryDirectory(dir=ROOT) as repo_dir:
                records = Path(repo_dir) / 'records.json'
                output = Path(repo_dir) / 'workflow-output.txt'
                records.write_text(json.dumps({'images': []}) + '\n')
                before = records.read_bytes()
                subprocess.run(
                    [sys.executable, str(ROOT / 'scripts/merge_registry_inventory.py'),
                     inventory_dir, str(records), str(output)],
                    cwd=ROOT, check=True, capture_output=True,
                )
                self.assertEqual(records.read_bytes(), before)
                self.assertIn('matrix=', output.read_text())
                subprocess.run(
                    [sys.executable, str(ROOT / 'scripts/merge_registry_inventory.py'),
                     inventory_dir, str(records), str(output)],
                    cwd=ROOT, check=True, capture_output=True,
                )
                self.assertEqual(records.read_bytes(), before)
                same = subprocess.run(
                    [sys.executable, str(ROOT / 'scripts/merge_registry_inventory.py'),
                     inventory_dir, str(records), str(records)],
                    cwd=ROOT, capture_output=True, text=True,
                )
                self.assertNotEqual(same.returncode, 0)

    def test_recover_reuses_existing_registry_version_for_this_commit(self):
        digest = 'sha256:' + 'a' * 64
        sha = 'b' * 40
        fake = r'''
docker() {
  if [[ "$1" == login ]]; then return 0; fi
  if [[ "$*" == *Manifest.Digest* ]]; then printf '%s\n' "$DIGEST"; return; fi
  if [[ "$*" == *json\ .Image* ]]; then printf '%s\n' "$IMAGE_JSON"; return; fi
  return 9
}
'''
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            output = root / 'github_output'
            env = dict(
                PATH='/usr/bin:/bin', HOME=str(root), RUNNER_TEMP=str(root),
                GITHUB_SHA=sha, GITHUB_RUN_ATTEMPT='1', GITHUB_OUTPUT=str(output),
                GH_TOKEN='fixture', GITHUB_ACTOR='fixture',
                GHCR_IMAGE='ghcr.io/hyperme-sh/hypermesh-cli/runtime',
                VERSION_TAG='v0.1.1',
                IMAGE_JSON=json.dumps({
                    'linux/amd64': {'config': {'Labels': {
                        'org.opencontainers.image.revision': sha,
                    }}},
                }),
                DIGEST=digest,
            )
            result = subprocess.run(
                ['bash', '-euo', 'pipefail', '-c', fake + (ROOT / 'scripts/recover-version-image.sh').read_text()],
                env=env, capture_output=True, text=True,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(output.read_text().strip(), f'digest={digest}')

    def _run_recover_with_mock_docker(self, fake_docker: str, **env):
        defaults = dict(
            PATH='/usr/bin:/bin',
            GITHUB_RUN_ATTEMPT='1',
            GH_TOKEN='fixture',
            GITHUB_ACTOR='fixture',
            GHCR_IMAGE='ghcr.io/hyperme-sh/hypermesh-cli/runtime',
            VERSION_TAG='v0.1.1',
        )
        defaults.update(env)
        return subprocess.run(
            ['bash', '-euo', 'pipefail', '-c', fake_docker + (ROOT / 'scripts/recover-version-image.sh').read_text()],
            env=defaults, capture_output=True, text=True,
        )

    def test_recover_fails_without_digest_on_revision_mismatch(self):
        digest = 'sha256:' + 'a' * 64
        sha = 'b' * 40
        fake = r'''
docker() {
  if [[ "$1" == login ]]; then return 0; fi
  if [[ "$*" == *Manifest.Digest* ]]; then printf '%s\n' "$DIGEST"; return; fi
  if [[ "$*" == *json\ .Image* ]]; then printf '%s\n' "$IMAGE_JSON"; return; fi
  return 9
}
'''
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            output = root / 'github_output'
            result = self._run_recover_with_mock_docker(
                fake,
                HOME=str(root), RUNNER_TEMP=str(root), GITHUB_OUTPUT=str(output), GITHUB_SHA=sha,
                IMAGE_JSON=json.dumps({
                    'linux/amd64': {'config': {'Labels': {
                        'org.opencontainers.image.revision': 'c' * 40,
                    }}},
                }),
                DIGEST=digest,
            )
            self.assertNotEqual(result.returncode, 0, result.stderr)
            self.assertFalse(output.exists())

    def test_recover_fails_without_digest_on_config_inspect_error(self):
        digest = 'sha256:' + 'a' * 64
        fake = r'''
docker() {
  if [[ "$1" == login ]]; then return 0; fi
  if [[ "$*" == *Manifest.Digest* ]]; then printf '%s\n' "$DIGEST"; return; fi
  if [[ "$*" == *json\ .Image* ]]; then return 1; fi
  return 9
}
'''
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            output = root / 'github_output'
            result = self._run_recover_with_mock_docker(
                fake,
                HOME=str(root), RUNNER_TEMP=str(root), GITHUB_OUTPUT=str(output),
                GITHUB_SHA='b' * 40, DIGEST=digest,
            )
            self.assertNotEqual(result.returncode, 0, result.stderr)
            self.assertFalse(output.exists())

    def test_mirror_latest_follows_main_tip_ownership(self):
        script = (ROOT / 'scripts/mirror-version-image.sh').read_text()
        self.assertIn('current=$(gh api', script)
        self.assertNotIn('if owns_main_tip', script)
        self.assertNotIn('GITHUB_RUN_ATTEMPT', script)
        mock = r'''
copy() { printf '%s\n' "$1" >> "$LATEST_CALLS"; }
gh() { printf '%s\n' "$MAIN_SHA"; }
target_ref=${ACR_IMAGE:?}
source_ref=${GHCR_IMAGE:?}
version=v0.1.1
digest=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
'''
        body = script[script.index('current=$(gh api'):script.index('[[ "$(digest_of "$target_ref:$version")"')]
        for main_sha, expect_latest in (('a' * 40, True), ('b' * 40, False)):
            with self.subTest(main=main_sha):
                with tempfile.TemporaryDirectory() as directory:
                    root = Path(directory)
                    latest = root / 'latest_calls.txt'
                    env = {
                        'PATH': '/usr/bin:/bin', 'HOME': str(root), 'RUNNER_TEMP': str(root),
                        'GITHUB_SHA': 'a' * 40, 'MAIN_SHA': main_sha,
                        'GITHUB_REPOSITORY': 'hyperme-sh/cli',
                        'GHCR_IMAGE': 'ghcr.io/hyperme-sh/hypermesh-cli/runtime',
                        'ACR_IMAGE': 'fixture.azurecr.io/hypermesh-cli',
                        'VERSION_TAG': 'v0.1.1',
                        'IMAGE_DIGEST': 'sha256:' + 'a' * 64,
                        'GITHUB_STEP_SUMMARY': str(root / 'summary'),
                        'LATEST_CALLS': str(latest),
                    }
                    result = subprocess.run(
                        ['bash', '-euo', 'pipefail', '-c', mock + body],
                        env=env, capture_output=True, text=True,
                    )
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertEqual(latest.exists(), expect_latest)

    def test_mirror_fails_when_gh_api_errors(self):
        script = (ROOT / 'scripts/mirror-version-image.sh').read_text()
        mock = r'''
gh() { printf 'GitHub API error (HTTP 503)\n' >&2; return 1; }
'''
        snippet = script[script.index('current=$(gh api'):script.index('if [[ "$current" == "$GITHUB_SHA" ]]; then')]
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            env = {
                'PATH': '/usr/bin:/bin', 'HOME': str(root), 'RUNNER_TEMP': str(root),
                'GITHUB_SHA': 'a' * 40,
                'GITHUB_REPOSITORY': 'hyperme-sh/cli',
                'GHCR_IMAGE': 'ghcr.io/hyperme-sh/hypermesh-cli/runtime',
                'ACR_IMAGE': 'fixture.azurecr.io/hypermesh-cli',
                'VERSION_TAG': 'v0.1.1',
                'IMAGE_DIGEST': 'sha256:' + 'a' * 64,
                'GITHUB_STEP_SUMMARY': str(root / 'summary'),
            }
            result = subprocess.run(
                ['bash', '-euo', 'pipefail', '-c', mock + snippet],
                env=env, capture_output=True, text=True,
            )
            self.assertEqual(result.returncode, 1, result.stderr)


if __name__ == '__main__':
    unittest.main()