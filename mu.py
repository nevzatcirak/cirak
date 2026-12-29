import subprocess,sys
E="engine.go"; S="store.go"
M=[
(E,"interrupted -> sends",'	case state == "interrupted":\n		return decision{kind: "hold", why: "interrupted"}\n','	case state == "interrupted":\n		return decision{kind: "send"}\n'),
(E,"unknown execution -> nothing",'	case !found || unresolved || state == "unknown":\n		return decision{kind: "hold", why: "unresolved"}\n','	case !found:\n		return decision{kind: "none"}\n	case unresolved || state == "unknown":\n		return decision{kind: "hold", why: "unresolved"}\n'),
(E,"unresolved -> sends",'	case !found || unresolved || state == "unknown":','	case !found:'),
(E,"running -> sends",'	case state == "completed" || state == "failed":','	case state == "completed" || state == "failed" || state == "running":'),
(E,"failed does not send",'	case state == "completed" || state == "failed":','	case state == "completed":'),
(E,"tick does not expire",'	before := len(rec.Waiting)\n	e.expireLocked(&rec, project, e.cfg.Now())','	before := len(rec.Waiting)\n'),
(E,"another author replaces",'		if m.From != r.From || m.State != StateWaiting || e.busy[m.ID] {','		if m.State != StateWaiting || e.busy[m.ID] {'),
(E,"no per-project cap",'		if waiting >= PerProjectWaiting {','		if false {'),
(E,"no hourly cap",'		if perSession >= PerSessionHour || perProject >= PerProjectHour {','		if false {'),
(E,"no key conflict (waiting)",'			if m.SHA8 != text8 {\n				return Result{}, fail(CodeKeyConflict, "this key was used for another text")\n			}\n			return resultOf(m, true), nil','			return resultOf(m, true), nil'),
(E,"send_now of a waiting message",'		if m.State != StateHeld {','		if false {'),
(E,"busy not repointed",'				for i := range rec.Waiting {\n					if rec.Waiting[i].ID == m.ID {\n						rec.Waiting[i].Behind = next\n					}\n				}','				_ = next'),
(E,"control characters allowed",'(unicode.IsControl(r) || !unicode.IsPrint(r) && !unicode.IsSpace(r))','false'),
(E,"no length bound",'	if len(t) > MaxBytes {','	if false {'),
(E,"a refused send keeps the message",'			e.endLocked(&rec, project, m.ID, "refused:"+strings.ToLower(code), "")\n		}\n		_ = e.st.save(project, rec)','		}\n		_ = e.st.save(project, rec)'),
(E,"idle send uses a new key",'e.cfg.Host.Send(ctx, r.Session, r.Text, r.Key, r.From)','e.cfg.Host.Send(ctx, r.Session, r.Text, id, r.From)'),
(E,"send key is short",'e.cfg.Host.Send(ctx, m.Session, m.Text, m.ID, m.From)','e.cfg.Host.Send(ctx, m.Session, m.Text, "k", m.From)'),
(E,"the send is not saved",'		case serr == nil:\n			e.endLocked(&rec, project, m.ID, "sent", exec)','		case serr == nil:\n			_ = exec'),
(E,"take_back does not end it",'		e.endLocked(&rec, project, id, "taken_back", "")\n		err := e.st.save','		err := e.st.save'),
(S,"file mode 0644",'tmp.Chmod(0o600)','tmp.Chmod(0o644)'),
(S,"unknown fields allowed",'	dec.DisallowUnknownFields()\n',''),
(E,"audit carries nothing of bytes",'Bytes: m.Bytes, SHA8: m.SHA8, Way: "after", Outcome: StateWaiting})','SHA8: m.SHA8, Way: "after", Outcome: StateWaiting})'),
]
for f,n,a,b in M:
    o=open(f).read()
    c=o.count(a)
    if c!=1: print("%-42s SKIP (%d)"%(n,c)); continue
    open(f,"w").write(o.replace(a,b))
    r=subprocess.run(["go","test","-count=1","-timeout","120s","."],capture_output=True,text=True)
    print("%-42s %s"%(n,"KILLED" if r.returncode else "SURVIVED"),flush=True)
    open(f,"w").write(o)
