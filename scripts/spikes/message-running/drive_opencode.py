# Starts `opencode serve` against fake_anthropic.py and sends a second and third prompt_async to a busy session (ADR-043 section 1.2).
# Needs the `opencode` binary on SPIKE_PATH. HOME and the XDG directories are sandbox directories.
import os,sys,json,time,socket,subprocess,shutil,urllib.request
import os, tempfile
HERE = os.path.dirname(os.path.abspath(__file__))
SB = os.environ.get("SPIKE_SANDBOX") or tempfile.mkdtemp(prefix="msg-spike-")
os.makedirs(SB + "/tmp", exist_ok=True)
W = HERE
def free():
    s=socket.socket(); s.bind(("127.0.0.1",0)); p=s.getsockname()[1]; s.close(); return p
def http(m,url,body=None,t=10):
    req=urllib.request.Request(url,method=m,data=json.dumps(body).encode() if body is not None else None,headers={"content-type":"application/json"})
    try:
        with urllib.request.urlopen(req,timeout=t) as r: return r.status,r.read().decode()
    except urllib.error.HTTPError as e: return e.code,e.read().decode()[:300]
    except Exception as e: return -1,str(e)[:200]
fp=free(); op=free(); logf=SB+"/oc.server.log"; open(logf,"w").close()
srv=subprocess.Popen([sys.executable,HERE+"/fake_anthropic.py",str(fp),logf]); time.sleep(0.6)
home=SB+"/oc-home"; shutil.rmtree(home,ignore_errors=True)
for d in ("work","data","cfg","cache","state"): os.makedirs(f"{home}/{d}",exist_ok=True)
cfg={"$schema":"https://opencode.ai/config.json","autoupdate":False,"share":"disabled","permission":{"bash":"allow","edit":"allow"},
     "model":"anthropic/claude-fake","small_model":"anthropic/claude-fake",
     "provider":{"anthropic":{"options":{"apiKey":"sk-ant-FAKEFAKE","baseURL":f"http://127.0.0.1:{fp}/v1"},"models":{"claude-fake":{"name":"fake","tool_call":True,"limit":{"context":200000,"output":8000}}}}}}
env=dict(HOME=home,PATH=os.environ.get("SPIKE_PATH","/usr/bin:/bin"),TMPDIR=SB+"/tmp",XDG_DATA_HOME=home+"/data",XDG_CONFIG_HOME=home+"/cfg",XDG_CACHE_HOME=home+"/cache",XDG_STATE_HOME=home+"/state",
         OPENCODE_CONFIG_CONTENT=json.dumps(cfg),OPENCODE_DISABLE_AUTOUPDATE="1",OPENCODE_DISABLE_MODELS_FETCH="1",OPENCODE_DISABLE_LSP_DOWNLOAD="1")
oclog=open(SB+"/oc.proc.log","w")
p=subprocess.Popen(["opencode","serve","--hostname","127.0.0.1","--port",str(op)],env=env,cwd=home+"/work",stdout=oclog,stderr=subprocess.STDOUT)
base=f"http://127.0.0.1:{op}"
for i in range(60):
    c,_=http("GET",base+"/session")
    if c==200: break
    time.sleep(0.5)
print("opencode up:",c,"after %.1fs"%(i*0.5))
T0=time.time()
def now(): return "%5.1fs"%(time.time()-T0)
c,b=http("POST",base+"/session",{"title":"spike"}); print("create session:",c,b[:100]); sid=json.loads(b)["id"]
body=lambda text:{"model":{"providerID":"anthropic","modelID":"claude-fake"},"parts":[{"type":"text","text":text}]}
c,b=http("POST",f"{base}/session/{sid}/prompt_async",body("SLEEP first please run bash")); print(now(),"prompt_async #1 ->",c,b[:80])
time.sleep(2.5)
c,b=http("GET",base+"/session/status"); print(now(),"status while it works:",c,b[:150])
c,b=http("POST",f"{base}/session/{sid}/prompt_async",body("SECOND while busy")); print(now(),"prompt_async #2 (busy) ->",c,b[:200])
time.sleep(1.5)
c,b=http("POST",f"{base}/session/{sid}/prompt_async",body("THIRD while busy")); print(now(),"prompt_async #3 (busy) ->",c,b[:200])
for i in range(40):
    time.sleep(1)
    c,b=http("GET",base+"/session/status")
    if b.strip() in ("{}","") : break
print(now(),"status at the end:",b[:100])
c,b=http("GET",f"{base}/session/{sid}/message")
try:
    ms=json.loads(b)
    for m in ms:
        info=m["info"]; txt=[ (pt.get("text") or pt.get("type")+":"+str(pt.get("tool",""))+":"+str(pt.get("state",{}).get("status","")))[:70] for pt in m["parts"]]
        print("  msg",info["role"],info.get("time",{}).get("created"),txt)
except Exception as e: print("messages parse:",e,b[:200])
print("--- what the fake model API was sent:")
for l in open(logf).read().splitlines():
    j=json.loads(l)
    if j["main"]: print("   t=%5.2f msgs=%d tool_result=%s sees=%s"%(j["t"],j["n_msgs"],j["has_tool_result"],[u[:40] for u in j["user_texts"]]))
p.terminate();
try: p.wait(5)
except Exception: p.kill()
srv.kill()
