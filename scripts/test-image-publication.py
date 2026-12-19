# Exercise registry version creation without any registry or Azure access.

from pathlib import Path
import runpy
import subprocess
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
        self.assertIn('mirror-version-image.sh', MIRROR)
        self.assertNotIn('publish-test-container.sh', WORKFLOW)
        self.assertIn('ghcr.io/hyperme-sh/hypermesh-cli/runtime', WORKFLOW)
        self.assertIn('needs: [tag, publication, evidence]', WORKFLOW)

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


if __name__ == '__main__':
    unittest.main()