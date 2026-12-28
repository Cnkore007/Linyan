"""Local lifecycle for a single, one-hour voice test. No boot or login item."""
from pathlib import Path
import fcntl,hashlib,json,os,re,subprocess,sys,time,urllib.request
ROOT=Path(__file__).resolve().parent
URL=ROOT/'voice.url'
STATE=ROOT/'voice.state'
def lock(name,wait=False):
    f=(ROOT/name).open('a')
    fcntl.flock(f,fcntl.LOCK_EX | (0 if wait else fcntl.LOCK_NB))
    return f
def fingerprint(key):
    return hashlib.sha256(key.encode('ascii')).hexdigest()
def publish(file,data):
    tmp=file.with_suffix(file.suffix+'.tmp')
    tmp.write_text(data)
    tmp.chmod(0o600)
    tmp.replace(file)
def state():
    d=json.loads(STATE.read_text())
    if not re.fullmatch(r'http://127\.0\.0\.1:[0-9]+/#[A-Za-z0-9_-]{32}',d['url']):raise ValueError()
    return d
def health():
    try:
        url=URL.read_text()
        if not re.fullmatch(r'http://127\.0\.0\.1:[0-9]+/#[A-Za-z0-9_-]{32}',url):return
        base,key=url.split('#')
        with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(base+'health',timeout=1) as r:
            if json.load(r)['instance']==fingerprint(key):return url
    except (OSError,ValueError,KeyError):pass
def start():
    gate=lock('launcher.lock',True)
    if health():
        watch()
        return
    with open('service.log','ab') as log,open('service.err','ab') as err:
        p=subprocess.Popen([sys.executable,'-u','voice.py'],stdin=subprocess.DEVNULL,
            stdout=log,stderr=err,cwd=ROOT,start_new_session=True,close_fds=True)
    for _ in range(240):
        if health():
            watch()
            return
        if p.poll() is not None:
            try: lock('voice.lock')
            except BlockingIOError:
                time.sleep(.25)
                continue
            break
        time.sleep(.25)
    raise SystemExit('本机服务未启动，请查看 service.err。')
def watch():
    with open('service.log','ab') as log,open('service.err','ab') as err:
        return subprocess.Popen([sys.executable,'-u','support.py','--standby',state()['id']],
            stdin=subprocess.DEVNULL,stdout=log,stderr=err,cwd=ROOT,start_new_session=True,close_fds=True)
def standby(instance):
    try: guard=lock('standby.lock')
    except BlockingIOError:return
    # Only recover the original test session. Never restart an active microphone or an action.
    while True:
        d=state()
        if d['id']!=instance or time.time()>=d['until'] or d.get('ended'):return
        try:
            f=lock('voice.lock')
        except BlockingIOError:
            time.sleep(2);continue
        f.close()
        time.sleep(.8)
        d=state()
        if d['id']!=instance or d.get('ended') or time.time()>=d['until']:return
        print(time.strftime('%T'),'recovering idle service',flush=True)
        os.execv(sys.executable,[sys.executable,'-u','voice.py','--resume',instance])
if __name__=='__main__':
    os.chdir(ROOT);os.umask(0o077)
    if sys.argv[1:2]==['--standby']:standby(sys.argv[2])
    else:
        start()
        if '--start-only' not in sys.argv:
            subprocess.run(['/usr/bin/open','-a','Google Chrome',health()],check=True)
