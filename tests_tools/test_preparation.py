import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'scripts'))

def load(name):
    spec = importlib.util.spec_from_file_location(name, ROOT/'scripts'/f'{name}.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module

class PreparationTests(unittest.TestCase):
    def test_image_inspection_creates_fresh_private_output(self):
        inspect = load('inspect-container')
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            image = root / 'image.tar'
            members = {
                'manifest.json': b'[{"Config":"config.json","Layers":[]}]',
                'config.json': b'{"config":{"User":"65532:65532"}}',
            }
            with tarfile.open(image, 'w') as archive:
                for name, data in members.items():
                    member = tarfile.TarInfo(name)
                    member.size = len(data)
                    archive.addfile(member, io.BytesIO(data))
            output = root / 'layers'
            for script in ('assert-no-source-bundles.py', 'inspect-container.py'):
                subprocess.run([sys.executable, ROOT / 'scripts' / script], cwd=root,
                               check=True, capture_output=True)
            self.assertEqual(output.stat().st_mode & 0o077, 0)
            self.assertEqual(json.loads((output / 'image-config.json').read_bytes()),
                             json.loads(members['config.json']))
            with self.assertRaises(FileExistsError):
                inspect.unpack_image(image, output)

    def test_image_archive_reader_refuses_links_and_pipes(self):
        archive = load('container_archive')
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / 'image.tar'
            source.touch()
            link = root / 'linked.tar'
            link.symlink_to(source)
            with self.assertRaises(OSError), archive.open_image_archive(link):
                self.fail('Symlink accepted')
            pipe = root / 'stream.tar'
            os.mkfifo(pipe)
            with self.assertRaisesRegex(ValueError, 'regular file'), archive.open_image_archive(pipe):
                self.fail('Pipe accepted')

    def test_layer_traversal_and_root_user_are_rejected(self):
        inspect = load('inspect-container')
        for member, user in [('../escape', '65532:65532'), ('safe', '')]:
            with self.subTest(member=member), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                layer = io.BytesIO()
                with tarfile.open(fileobj=layer, mode='w') as archive:
                    entry = tarfile.TarInfo(member);entry.size=1
                    archive.addfile(entry, io.BytesIO(b'x'))
                with tarfile.open(root/'image.tar', 'w') as archive:
                    for name, data in {'layer.tar':layer.getvalue(), 'manifest.json':b'[{"Config":"config.json","Layers":["layer.tar"]}]', 'config.json':json.dumps({'config':{'User':user}}).encode()}.items():
                        entry=tarfile.TarInfo(name);entry.size=len(data);archive.addfile(entry,io.BytesIO(data))
                with self.assertRaises(ValueError):
                    inspect.unpack_image(root/'image.tar', root/'out')
                self.assertFalse((root/'escape').exists())

    def test_shallow_history_refused(self):
        module=load('review-history')
        with patch.object(module, 'git', return_value=b'true\n'):
            with self.assertRaises(ValueError):module.review(Path('/unused'))

    def test_notice_inventory_cannot_silently_lose_dependency(self):
        module=load('prepare-notices')
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory);(root/'licenses').mkdir()
            (root/'licenses/modules.json').write_text('[]')
            with patch.object(module.subprocess,'check_output',return_value=b'{"Require":[{"Path":"example.com/a","Version":"v1.0.0"}]}'):
                with self.assertRaises(ValueError):module.prepare(root,root/'out')

    def test_json_stream_handles_multiple_modules(self):
        self.assertEqual(list(load('prepare-notices').documents(' {"a":1}\n {"b":2}')), [{'a':1},{'b':2}])

    def test_pr_has_no_publication_and_no_artifacts(self):
        source=(ROOT/'.github/workflows/container.yml').read_text()
        preparation=source.split('  preparation:',1)[1].split('  publication:',1)[0]
        self.assertNotIn('packages: write',preparation)
        self.assertNotIn('publish-test-container',preparation)
        self.assertIn("github.event_name == 'push' && github.ref == 'refs/heads/main'",source)
        for path in (ROOT/'.github/workflows').glob('*.yml'):
            self.assertNotIn('upload-artifact',path.read_text())
            self.assertNotIn('download-artifact',path.read_text())

    def test_notice_bytes_cannot_change(self):
        import hashlib
        module=load('prepare-notices')
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory);upstream=root/'cache';upstream.mkdir()
            (upstream/'LICENSE').write_bytes(b'original')
            folder=root/'licenses/dependencies/example.com/module';folder.mkdir(parents=True)
            (folder/'LICENSE').write_bytes(b'changed')
            (root/'licenses/modules.json').write_text(json.dumps([{'module':'example.com/module','version':'v1.0.0','files':{'LICENSE':hashlib.sha256(b'original').hexdigest()}}]))
            outputs=[b'{"Require":[{"Path":"example.com/module","Version":"v1.0.0"}]}',json.dumps({'Path':'example.com/module','Version':'v1.0.0','Dir':str(upstream)}).encode()]
            with patch.object(module.subprocess,'check_output',side_effect=outputs), patch.object(module.subprocess,'run'):
                with self.assertRaisesRegex(ValueError,'notice bytes changed'):module.prepare(root,root/'out')

    def test_publisher_rejects_pr_or_changed_image(self):
        import os
        import subprocess
        fake='''
gh() { printf '%s\\n' "$GITHUB_SHA"; }
docker() {
 case "$1 $2" in
 'image inspect')
 if [[ "$*" == *org.opencontainers.image.revision* ]]; then printf '%s\\n' "$GITHUB_SHA";
 else printf '%s\\n' "$IMAGE_ID"; fi ;;
 'login '*) cat >/dev/null ;;
 'push '*) printf '%s\\n' "$2" >> "$CALLS" ;;
 *) : ;;
 esac
}
'''
        for event,identity,success in [('pull_request','sha256:a',False),('push','sha256:b',False),('push','sha256:a',True)]:
            with self.subTest(event=event,identity=identity), tempfile.TemporaryDirectory() as directory:
                root=Path(directory)
                env=dict(os.environ,GITHUB_SHA='a'*40,GITHUB_REPOSITORY='Example/CLI',CLI_TEST_IMAGE='ghcr.io/hyperme-sh/hypermesh-cli/runtime:test',QUALIFIED_REF='cli:fixture',QUALIFIED_ID='sha256:a',IMAGE_ID=identity,GITHUB_EVENT_NAME=event,GITHUB_REF='refs/heads/main',GH_TOKEN='fixture',GITHUB_ACTOR='fixture',DOCKER_CONFIG=str(root/'login'),GITHUB_STEP_SUMMARY=str(root/'summary'),CALLS=str(root/'calls'))
                result=subprocess.run(['bash','-c',fake+(ROOT/'scripts/publish-test-container.sh').read_text()],env=env,capture_output=True)
                self.assertEqual(result.returncode==0,success)
                self.assertEqual((root/'calls').exists(),success)
                if success:
                    self.assertEqual((root/'calls').read_text().strip(), env['CLI_TEST_IMAGE'])

    def test_image_cannot_inherit_routing_environment(self):
        inspect=load('inspect-container')
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory)
            with tarfile.open(root/'image.tar','w') as archive:
                for name,data in {'manifest.json':b'[{"Config":"config.json","Layers":[]}]','config.json':json.dumps({'config':{'User':'65532:65532','Env':['HYPERMESH_API_BASE=https://untrusted.invalid']}}).encode()}.items():
                    entry=tarfile.TarInfo(name);entry.size=len(data);archive.addfile(entry,io.BytesIO(data))
            with self.assertRaisesRegex(ValueError,'routing'):inspect.unpack_image(root/'image.tar',root/'out')

    def test_privileged_actions_and_base_are_immutable_build_inputs(self):
        import re
        source=(ROOT/'.github/workflows/container.yml').read_text()
        for reference in re.findall(r'uses: (\S+)',source):
            self.assertRegex(reference,r'@[a-f0-9]{40}$')
        self.assertEqual((ROOT/'Dockerfile').read_text().splitlines()[0],
                         'FROM gcr.io/distroless/static-debian12:nonroot')

    def test_base_source_tampering_is_rejected(self):
        import hashlib
        module=load('prepare-base')
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory);(root/'recipe.tar.gz').write_bytes(b'changed')
            manifest={'schema_version':1,'publication_cleared':False,'packages':[],
                'recipe_reference':{'filename':'recipe.tar.gz','url':'https://codeload.github.com/example/project/tar.gz/commit','size':8,'sha256':hashlib.sha256(b'original').hexdigest()}}
            with self.assertRaisesRegex(ValueError,'source changed'):module.verify_sources(manifest,root)

    def test_base_layers_cannot_drift(self):
        module=load('prepare-base')
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory);(root/'image-config.json').write_text('{"rootfs":{"diff_ids":["changed"]}}')
            with self.assertRaisesRegex(ValueError,'layers changed'):module.verify_layers({'diff_ids':['expected']},root)

    def test_base_source_redirects_refused(self):
        with self.assertRaises(ValueError):load('prepare-base').NoRedirects().redirect_request(None,None,302,'Found',{},'https://untrusted.invalid')

    def test_registry_pagination_cannot_escape(self):
        module=load('inventory_registry')
        for url in ['https://untrusted.invalid/v2/hyperme-sh/hypermesh-cli/runtime/tags/list',
                    'https://ghcr.io/v2/other/repo/tags/list',
                    'https://ghcr.io/v2/hyperme-sh/hypermesh-cli/runtime/%2e%2e/private']:
            with self.subTest(url=url), self.assertRaises(ValueError):module.registry_url(url)

    def test_old_digest_selection_is_retained(self):
        module=load('merge_registry_inventory')
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory)
            repo='hyperme-sh/hypermesh-cli/runtime'
            (root/'runtime').write_text('matrix='+json.dumps({'include':[{'repository':repo,'digest':'sha256:'+'a'*64}]}))
            older={'repository':repo,'digest':'sha256:'+'b'*64,'run_url':'https://github.com/hyperme-sh/hypermesh-cli/actions/runs/1'}
            self.assertEqual(len(module.merge(root,{'images':[older,older]})),2)
            older['run_url']='https://github.com/hyperme-sh/cli/actions/runs/2'
            self.assertEqual(len(module.merge(root,{'images':[older]})),2)
            older['repository']='other/repo'
            with self.assertRaises(ValueError):module.merge(root,{'images':[older]})

    def test_source_classification_is_bound_to_exact_archive_and_member(self):
        import hashlib
        module=load('classify_base_findings')
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory);folder=root/'0/usr/share/doc/hypermesh-cli/base-sources';folder.mkdir(parents=True)
            path=folder/'source.tar.gz';data=b'public package identifier\n'
            with tarfile.open(path,'w:gz') as archive:
                entry=tarfile.TarInfo('lock.json');entry.size=len(data);archive.addfile(entry,io.BytesIO(data))
            manifest={'archives':[{'filename':path.name,'sha256':hashlib.sha256(path.read_bytes()).hexdigest()}]}
            baseline={'members':[{'archive':path.name,'member':'lock.json','sha256':hashlib.sha256(data).hexdigest(),'rules':{'generic-api-key':[1]}}]}
            finding={'File':str(path)+'!lock.json','StartLine':1,'RuleID':'generic-api-key'}
            self.assertEqual(module.classify([finding],root,manifest,baseline),(1,[]))
            finding['StartLine']=2
            self.assertEqual(module.classify([finding],root,manifest,baseline),(0,[finding]))
            finding['StartLine']=1;path.write_bytes(b'changed archive')
            self.assertEqual(module.classify([finding],root,manifest,baseline),(0,[finding]))
