# Runs `claude -p --input-format stream-json ...` against fake_anthropic.py and writes planned lines to its standard input (ADR-043 section 1.1).
# Needs the `claude` binary on SPIKE_PATH. Never reads a user configuration: HOME is a sandbox directory.
import os,sys,json,time,socket,subprocess,threading,signal,shutil
import os, tempfile
HERE = os.path.dirname(os.path.abspath(__file__))
SB = os.environ.get("SPIKE_SANDBOX") or tempfile.mkdtemp(prefix="msg-spike-")
os.makedirs(SB + "/tmp", exist_ok=True)
W = HERE
def free():
    s=socket.socket(); s.bind(("127.0.0.1",0)); p=s.getsockname()[1]; s.close(); return p
def user(text): return json.dumps({"type":"user","message":{"role":"user","content":[{"type":"text","text":text}]}})+"\n"
def run(name,plan,extra_args=(),home=None,wait_end=45,close_after=None,resume=None,expect=1,keep=False):
    """plan: list of (delay_seconds_from_start, stdin_line). close_after: seconds after which stdin is closed (None: after the last result)"""
    port=free(); logf=f"{SB}/{name}.server.log"; open(logf,"w").close()
    srv=subprocess.Popen([sys.executable,HERE+"/fake_anthropic.py",str(port),logf])
    time.sleep(0.6)
    home=home or f"{SB}/home-{name}"
    if not keep: shutil.rmtree(home,ignore_errors=True)
    os.makedirs(home+"/work",exist_ok=True)
    env=dict(HOME=home,PATH=os.environ.get("SPIKE_PATH","/usr/bin:/bin"),TMPDIR=SB+"/tmp",ANTHROPIC_BASE_URL=f"http://127.0.0.1:{port}",ANTHROPIC_API_KEY="sk-ant-api03-FAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKE",
             CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC="1",DISABLE_TELEMETRY="1",DISABLE_AUTOUPDATER="1",CLAUDE_CODE_DISABLE_AUTO_MEMORY="1")
    argv=["claude","-p","--input-format","stream-json","--output-format","stream-json","--verbose","--replay-user-messages","--permission-mode","bypassPermissions","--model","claude-fake","--tools","Bash"]+list(extra_args)
    t0=time.time(); out=[]
    p=subprocess.Popen(argv,env=env,cwd=home+"/work",stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True,bufsize=1)
    def rd():
        for line in p.stdout:
            try: j=json.loads(line)
            except Exception: j={"raw":line[:100]}
            out.append((round(time.time()-t0,2),j))
    th=threading.Thread(target=rd,daemon=True); th.start()
    def feed():
        for d,line in plan:
            while time.time()-t0<d: time.sleep(0.05)
            try: p.stdin.write(line); p.stdin.flush()
            except Exception as e: out.append((round(time.time()-t0,2),{"stdin_error":str(e)}))
        if close_after is not None:
            while time.time()-t0<close_after: time.sleep(0.05)
            try: p.stdin.close()
            except Exception: pass
    threading.Thread(target=feed,daemon=True).start()
    # stdin is closed after the last 'result' event when close_after is None
    closed=False
    while time.time()-t0<wait_end and p.poll() is None:
        time.sleep(0.2)
        if close_after is None and not closed:
            nres=sum(1 for _,j in out if j.get("type")=="result")
            if nres>=expect:
                time.sleep(0.5)
                try: p.stdin.close()
                except Exception: pass
                closed=True
    if p.poll() is None: p.kill()
    p.wait(); th.join(2); srv.kill(); srv.wait()
    err=p.stderr.read()[:300]
    return out,open(logf).read(),p.returncode,err,home
def show(out,keep=("system","user","assistant","result","control_response","stream_event","rate_limit_event")):
    for t,j in out:
        ty=j.get("type"); st=j.get("subtype","")
        if ty=="system" and st not in ("init","status"): pass
        if ty in keep or "raw" in j or "stdin_error" in j:
            txt=""
            if ty=="user":
                c=j["message"]["content"]; txt=json.dumps(c)[:110]
            elif ty=="assistant": txt=json.dumps(j["message"]["content"])[:130]
            elif ty=="result": txt="turns=%s is_error=%s result=%r"%(j.get("num_turns"),j.get("is_error"),str(j.get("result"))[:130])
            elif ty=="system": txt=st
            else: txt=json.dumps(j)[:100]
            print("  %5.2fs %-10s %-12s %s"%(t,ty,st,txt))
