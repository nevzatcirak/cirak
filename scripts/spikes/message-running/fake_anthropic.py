# A fake Anthropic Messages API for the MESSAGE-RUNNING spike (ADR-043). Deterministic: it names, in its reply, the user texts it was sent.
# usage: python3 fake_anthropic.py PORT LOGFILE
import json,sys,time,threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
LOG=open(sys.argv[2],"a",buffering=1); PORT=int(sys.argv[1]); T0=time.time()
def texts(msg):
    c=msg.get("content")
    if isinstance(c,str): return [("text",c)]
    out=[]
    for b in c or []:
        if b.get("type")=="text": out.append(("text",b.get("text","")))
        elif b.get("type")=="tool_result": out.append(("tool_result",str(b.get("content"))[:40]))
        elif b.get("type")=="tool_use": out.append(("tool_use",b.get("name")))
    return out
def sse(h,events):
    for e,d in events:
        h.wfile.write(("event: %s\ndata: %s\n\n"%(e,json.dumps(d))).encode()); h.wfile.flush()
def msg_events(blocks,stop):
    ev=[("message_start",{"type":"message_start","message":{"id":"msg_%d"%int(time.time()*1000),"type":"message","role":"assistant","model":"claude-fake","content":[],"stop_reason":None,"stop_sequence":None,"usage":{"input_tokens":10,"output_tokens":1}}})]
    for i,b in enumerate(blocks):
        if b[0]=="text":
            ev+= [("content_block_start",{"type":"content_block_start","index":i,"content_block":{"type":"text","text":""}}),("content_block_delta",{"type":"content_block_delta","index":i,"delta":{"type":"text_delta","text":b[1]}}),("content_block_stop",{"type":"content_block_stop","index":i})]
        else:
            ev+= [("content_block_start",{"type":"content_block_start","index":i,"content_block":{"type":"tool_use","id":"toolu_%d"%int(time.time()*1000),"name":TOOLNAME[0],"input":{}}}),("content_block_delta",{"type":"content_block_delta","index":i,"delta":{"type":"input_json_delta","partial_json":json.dumps(b[1])}}),("content_block_stop",{"type":"content_block_stop","index":i})]
    ev+=[("message_delta",{"type":"message_delta","delta":{"stop_reason":stop,"stop_sequence":None},"usage":{"output_tokens":20}}),("message_stop",{"type":"message_stop"})]
    return ev
TOOLNAME=['Bash']
class H(BaseHTTPRequestHandler):
    def log_message(self,*a): pass
    def do_POST(self):
        n=int(self.headers.get("content-length","0")); body=self.rfile.read(n)
        try: j=json.loads(body)
        except Exception: j={}
        msgs=j.get("messages",[]); model=j.get("model","")
        for tl in j.get('tools') or []:
            if str(tl.get('name','')).lower()=='bash': TOOLNAME[0]=tl['name']
        users=[t for m in msgs if m.get("role")=="user" for k,t in texts(m) if k=="text" and not t.startswith("<system-reminder>")]
        has_tr=any(k=="tool_result" for m in msgs for k,_ in texts(m))
        main = bool(j.get("tools")) and "haiku" not in model
        LOG.write(json.dumps({"t":round(time.time()-T0,2),"path":self.path,"model":model,"main":main,"stream":j.get("stream"),"n_msgs":len(msgs),"user_texts":users,"has_tool_result":has_tr})+"\n")
        if not main:
            if j.get("stream"):
                self.send_response(200); self.send_header("content-type","text/event-stream"); self.end_headers(); sse(self,msg_events([("text","title")],"end_turn"))
            else:
                b=json.dumps({"id":"msg_x","type":"message","role":"assistant","model":model,"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}).encode()
                self.send_response(200); self.send_header("content-type","application/json"); self.send_header("content-length",str(len(b))); self.end_headers(); self.wfile.write(b)
            return
        last=users[-1] if users else ""
        if has_tr: blocks=[("text","after-tool; the model sees user texts: "+" | ".join(users))]; stop="end_turn"
        elif "SLEEP" in last and "SLEEP" in users[0] and len(users)==1: blocks=[("tool",{"command":"sleep 6; echo step1-done"})]; stop="tool_use"
        else: blocks=[("text","reply; the model sees user texts: "+" | ".join(users))]; stop="end_turn"
        self.send_response(200); self.send_header("content-type","text/event-stream"); self.end_headers()
        time.sleep(5 if (users and 'SLOWTEXT' in users[0]) else 0.3); sse(self,msg_events(blocks,stop))
ThreadingHTTPServer(("127.0.0.1",PORT),H).serve_forever()
