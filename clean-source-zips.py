import os, pathlib, subprocess, zipfile, sys
root=pathlib.Path.cwd().resolve()
keep=os.environ.get('KEEP_ZIP','')
if not keep or not (root/keep).resolve().is_relative_to(root) or not (root/keep).is_file():
    sys.exit('Built source ZIP missing; refusing cleanup')
def matching(p):
    try:
        with zipfile.ZipFile(p) as z:
            names={n.replace(chr(92),'/') for n in z.namelist()}
            for n in names:
                if n.split('/')[-1]!='go.mod':continue
                prefix=n[:-6]
                if prefix+'main.go' in names and prefix+'ui.html' in names:
                    with z.open(n) as f:
                        if 'module magis' in [x.strip() for x in f.read(4096).decode('utf-8',errors='replace').splitlines()]:
                            return True
    except (OSError,zipfile.BadZipFile): pass
    return False
if not matching(root/keep):sys.exit('Built ZIP did not match; refusing cleanup')
tracked=subprocess.run(['git','ls-files','-z'],check=True,capture_output=True).stdout.decode().split(chr(0))
for name in tracked:
    p=root/name
    if name==keep or p.suffix.lower()!='.zip' or '.github' in pathlib.PurePosixPath(name).parts or p.is_symlink() or not p.is_file():
        continue
    if matching(p):
        print('Deleting older source ZIP:',name)
        p.unlink()
