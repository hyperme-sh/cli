"""Inspect every retained layer of the job-local image.tar without executing it."""
import json
from pathlib import Path, PurePosixPath
import tarfile

from container_archive import open_image_archive

def unpack_image(archive, destination, *, enforce_user=True):
    destination.mkdir(mode=0o700, parents=True)
    # Inspect every final-image layer, including deleted lower-layer files.
    with open_image_archive(archive) as outer:
        manifest=json.load(outer.extractfile('manifest.json'))
        if len(manifest)!=1:raise ValueError('Expected one saved image')
        config=json.load(outer.extractfile(manifest[0]['Config']))
        if enforce_user and config.get('config',{}).get('User')!='65532:65532':raise ValueError('Runtime must be unprivileged')
        for variable in config.get('config', {}).get('Env', []):
            key = variable.partition('=')[0]
            if key.startswith(('HYPERMESH_', 'CONDUCTOR_')):
                raise ValueError('Image must not inherit routing or credential configuration')
        for i,name in enumerate(manifest[0]['Layers']):
            target=destination/str(i);target.mkdir(parents=True)
            with tarfile.open(fileobj=outer.extractfile(name)) as layer:
                members=[]
                for member in layer:
                    path=PurePosixPath(member.name)
                    if path.is_absolute() or '..' in path.parts:raise ValueError('Unsafe layer path')
                    # No links/devices are materialized; scan regular bytes in every layer.
                    if member.isfile() or member.isdir():members.append(member)
                layer.extractall(target,members=members,filter='data')
        with (destination / 'image-config.json').open('x', encoding='utf-8') as output:
            json.dump(config, output, indent=2)
        return {"layers":len(manifest[0]["Layers"]),"user":config.get("config",{}).get("User", "")}



if __name__ == '__main__':
    print(json.dumps(unpack_image('image.tar', Path('layers'))))
