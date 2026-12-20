import os, pathlib, stat, sys, zipfile, subprocess
root=pathlib.Path(os.environ['GITHUB_WORKSPACE']).resolve()
def report_project(project):
    project=str(project)
    if chr(10) in project or chr(13) in project: sys.exit('Invalid project path')
    with open(os.environ['GITHUB_ENV'],'a',encoding='utf-8') as f: f.write('BRIDGE_SOURCE='+project+chr(10))
    print('Resolved source project:',project)
private=root/'private-source'
for folder in (private,root):
    if (folder/'go.mod').is_file() and (folder/'main.go').is_file() and not os.environ.get('SOURCE_ZIP','').strip():
        report_project(folder)
        sys.exit(0)
if private.is_dir():
    root=private
requested=os.environ.get('SOURCE_ZIP','').strip()
if requested:
    archive=(root/requested).resolve()
    if not archive.is_relative_to(root) or not archive.is_file() or archive.suffix.lower()!='.zip':
        sys.exit('Select a ZIP inside the repository.')
else:
    candidates=[]
    for p in root.rglob('*'):
        if not p.is_file() or p.suffix.lower()!='.zip' or any(x in ('.git','.github') for x in p.relative_to(root).parts):
            continue
        try:
            with zipfile.ZipFile(p) as z:
                names={n.replace(chr(92),'/') for n in z.namelist()}
                for n in names:
                    if n.split('/')[-1]!='go.mod': continue
                    prefix=n[:-6]
                    if prefix+'main.go' not in names or prefix+'ui.html' not in names: continue
                    with z.open(n) as f:
                        module=f.read(4096).decode('utf-8',errors='replace').splitlines()
                    if any(line.strip()=='module magis' for line in module):
                        stamp=subprocess.run(['git','log','-1','--format=%ct','--',str(p.relative_to(root))],cwd=root,capture_output=True,text=True,check=True).stdout.strip()
                        candidates.append((int(stamp or 0),str(p.relative_to(root)),p))
                        break
        except (zipfile.BadZipFile,OSError):
            print('Skipping unreadable ZIP:',p.name)
    if not candidates:
        sys.exit('No Magis Bridge source ZIP found. Expected module magis with main.go and ui.html.')
    candidates.sort(key=lambda x:(x[0],x[1]),reverse=True)
    archive=candidates[0][2]
    print('Matching ZIPs:',len(candidates),'Selected:',archive.relative_to(root))
if os.environ.get('GITHUB_OUTPUT'):
    rel=str(archive.relative_to(root)).replace(os.sep,'/')
    if chr(10) in rel or chr(13) in rel: sys.exit('Invalid ZIP name')
    with open(os.environ['GITHUB_OUTPUT'],'a',encoding='utf-8') as f: f.write('archive='+rel+'\n')
dest=pathlib.Path(os.environ['RUNNER_TEMP'])/'bridge-source'
dest.mkdir(exist_ok=False)
with zipfile.ZipFile(archive) as z:
    total=0
    if len(z.infolist())>100000: sys.exit('Too many ZIP entries')
    for info in z.infolist():
        name=info.filename.replace('\\','/')
        parts=pathlib.PurePosixPath(name).parts
        if not parts or name.startswith('/') or any(p in ('..','.') or ':' in p for p in parts) or stat.S_ISLNK(info.external_attr>>16):
            sys.exit('Unsafe ZIP entry')
        target=dest.joinpath(*parts).resolve()
        if not target.is_relative_to(dest): sys.exit('Unsafe ZIP path')
        total+=info.file_size
        if total>4*1024**3: sys.exit('Extracted ZIP exceeds 4 GiB')
        if info.is_dir(): target.mkdir(parents=True,exist_ok=True)
        else:
            target.parent.mkdir(parents=True,exist_ok=True)
            with z.open(info) as src, target.open('xb') as out:
                import shutil
                shutil.copyfileobj(src,out)
mods=[p for p in dest.rglob('go.mod') if '.git' not in p.parts and 'vendor' not in p.parts]
if len(mods)!=1: sys.exit('Expected exactly one Go project in ZIP; found '+str(len(mods)))
project=str(mods[0].parent)
if '\n' in project or '\r' in project: sys.exit('Invalid project path')
with open(os.environ['GITHUB_ENV'],'a',encoding='utf-8') as f:
    f.write('BRIDGE_SOURCE='+project+'\n')
print('Resolved source project:',project)
