import os, sys, json
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from drive_claude import *
# ---- scenario file s1.py (A) ----
def scenario_s1():
    print("== A: a second user message at 2.5 s, while the first turn's tool (sleep 6) is RUNNING")
    out,log,rc,err,home=run("A",[(0.0,user("SLEEP please run the tool")),(2.5,user("SECOND message sent while it works"))])
    show(out); print("  exit",rc,err[:150]); print("  --- what the fake model API was sent (main requests):")
    for l in log.splitlines():
        j=json.loads(l)
        if j["main"]: print("   t=%5.2f msgs=%d tool_result=%s user_texts=%s"%(j["t"],j["n_msgs"],j["has_tool_result"],j["user_texts"]))
# ---- scenario file s2.py (B C E H) ----
def scenario_s2():
    def rep(name,plan,**kw):
        out,log,rc,err,home=run(name,plan,**kw)
        show(out); print("  exit",rc,"|",err[:100].replace("\n"," "))
        for l in log.splitlines():
            j=json.loads(l)
            if j["main"]: print("   API t=%5.2f msgs=%d tool_result=%s sees=%s"%(j["t"],j["n_msgs"],j["has_tool_result"],[u[:60] for u in j["user_texts"]]))
        return out,log
    print("== B: the second message after the first turn finished (stdin kept open)")
    rep("B",[(0.0,user("hello one")),(3.0,user("hello two, after the first result"))],expect=2)
    print("== C: the second message 0.1 s after the first, before the model answered")
    rep("C",[(0.0,user("SLEEP first")),(0.1,user("SECOND very early"))])
    print("== E: two messages while the tool runs")
    rep("E",[(0.0,user("SLEEP first")),(2.0,user("SECOND-a")),(3.0,user("THIRD-b"))])
    print("== H: stdin closed right after the first message while the tool runs (does the turn finish?)")
    rep("H",[(0.0,user("SLEEP first"))],close_after=1.0,wait_end=30)
# ---- scenario file s3.py (D1 D2 R) ----
def scenario_s3():
    def rep(name,plan,**kw):
        out,log,rc,err,home=run(name,plan,**kw)
        show(out); print("  exit",rc)
        for l in log.splitlines():
            j=json.loads(l)
            if j["main"]: print("   API t=%5.2f msgs=%d tool_result=%s sees=%s"%(j["t"],j["n_msgs"],j["has_tool_result"],[u[:50] for u in j["user_texts"]]))
        return out,log,home
    print("== D1: a second message while the MODEL is still answering a text-only turn (no tool step), at 1.5 s of 5 s")
    rep("D1",[(0.0,user("SLOWTEXT first")),(1.5,user("SECOND during the model call"))],expect=2)
    print("== D2: interrupt while the tool runs (control_request), then a new instruction")
    ctl=json.dumps({"type":"control_request","request_id":"req-int-1","request":{"subtype":"interrupt"}})+"\n"
    out,log,home=rep("D2",[(0.0,user("SLEEP first")),(2.0,ctl),(3.5,user("NEW instruction: do this now"))],expect=2,wait_end=40)
    sid=[j.get("session_id") for t,j in out if j.get("type")=="system" and j.get("subtype")=="init"][0]
    print("  session id seen:",sid[:8],"...")
    print("== R: --resume that session in a NEW process (the history the model sees)")
    out,log,home=rep("R",[(0.0,user("after resume: what do you see"))],extra_args=["--resume",sid],home=SB+"/home-D2",keep=True)
# ---- scenario file s4.py (U) ----
def scenario_s4():
    import uuid
    u1=str(uuid.uuid4()); u2=str(uuid.uuid4())
    def userid(text,u): return json.dumps({"type":"user","uuid":u,"message":{"role":"user","content":[{"type":"text","text":text}]}})+"\n"
    out,log,rc,err,home=run("U",[(0.0,userid("SLEEP first",u1)),(2.0,userid("SECOND mid-turn",u2))])
    print("sent uuids:",u1[:8],u2[:8])
    for t,j in out:
        if j.get("type")=="user":
            d={k:(v if k!="message" else "...") for k,v in j.items()}
            print("  %5.2fs"%t,json.dumps(d)[:300])
    for t,j in out:
        if j.get("type")=="system" and j.get("subtype")=="init":
            print("  init keys:",sorted(j.keys())); break
    r=[j for t,j in out if j.get("type")=="result"][0]
    print("  result keys:",sorted(r.keys()))
# ---- scenario file s6.py (X) ----
def scenario_s6():
    import uuid
    u1=str(uuid.uuid4()); u2=str(uuid.uuid4())
    def userid(text,u): return json.dumps({"type":"user","uuid":u,"message":{"role":"user","content":[{"type":"text","text":text}]}})+"\n"
    cancel=json.dumps({"type":"control_request","request_id":"req-cancel-1","request":{"subtype":"cancel_async_message","message_uuid":u2}})+"\n"
    out,log,rc,err,home=run("X",[(0.0,userid("SLEEP first",u1)),(1.5,userid("SECOND, to be taken back",u2)),(3.0,cancel)])
    for t,j in out:
        if j.get("type") in ("control_response","result") or (j.get("type")=="user" and j.get("isReplay")):
            print("  %5.2fs %s"%(t,json.dumps(j)[:330]))
    for l in log.splitlines():
        j=json.loads(l)
        if j["main"]: print("   API t=%5.2f sees=%s"%(j["t"],[u[:45] for u in j["user_texts"]]))
# ---- scenario file s7.py (P) ----
def scenario_s7():
    def userp(text,pr): return json.dumps({"type":"user","priority":pr,"message":{"role":"user","content":[{"type":"text","text":text}]}})+"\n"
    for pr in ("now","next","later"):
        print("== priority:",pr)
        out,log,rc,err,home=run("P"+pr,[(0.0,user("SLEEP first")),(2.0,userp("SECOND prio-"+pr,pr))],expect=2 if pr!="next" else 1,wait_end=40)
        for t,j in out:
            ty=j.get("type")
            if ty=="result": print("   %5.2fs result %s turns=%s is_error=%s"%(t,j.get("subtype"),j.get("num_turns"),j.get("is_error")))
            if ty=="user" and j.get("isReplay"): print("   %5.2fs replay %s"%(t,json.dumps(j["message"]["content"])[:70]))
            if ty=="user" and "tool_use_result" in j: print("   %5.2fs tool_result %s"%(t,json.dumps(j["tool_use_result"])[:80]))
        for l in log.splitlines():
            j=json.loads(l)
            if j["main"]: print("   API t=%5.2f sees=%s"%(j["t"],[u[:50] for u in j["user_texts"]]))
# ---- scenario file s8.py (V) ----
def scenario_s8():
    import uuid
    u1=str(uuid.uuid4()); u2=str(uuid.uuid4())
    def userid(text,u): return json.dumps({"type":"user","uuid":u,"message":{"role":"user","content":[{"type":"text","text":text}]}})+"\n"
    out,log,rc,err,home=run("V",[(0.0,userid("SLEEP first",u1)),(2.0,userid("SECOND mid-turn",u2))])
    print("sent",u1[:8],u2[:8])
    for t,j in out:
        if j.get("type")=="result": print("result num_turns",j.get("num_turns"),"user_message_uuids=",[x[:8] for x in j.get("user_message_uuids",[])],"queued_turn_count=",j.get("queued_turn_count"))
    out,log,rc,err,home=run("V2",[(0.0,userid("SLOWTEXT first",u1)),(1.5,userid("SECOND during model call",u2))],expect=2)
    for t,j in out:
        if j.get("type")=="result": print("D1-like result at %.1fs"%t,"user_message_uuids=",[x[:8] for x in j.get("user_message_uuids",[])])

if __name__ == "__main__":
    which = sys.argv[1:] or ["s1","s2","s3","s4","s6","s7","s8"]
    for w in which:
        globals()["scenario_" + w]()
