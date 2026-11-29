package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// #610 P3-N1 (= #611 P3-5): a TLS certificate or key path inside the unit's credentials directory that is not one
// clean credential name (../x) is REFUSED by `doctor --from-unit`, like the token and the OpenCode password. Mutation:
// delete the two credInvalid refusals of checkTLS (the whole suite stayed green before this test).
func TestFromUnitTLSPathThatIsNotACleanCredentialNameIsRefused(t *testing.T) {
	for _, which := range []string{"CIRAK_TLS_CERT", "CIRAK_TLS_KEY"} {
		for _, tail := range []string{"../x", "a/b", "./tls"} {
			s := newUnitScn(t)
			cert, key := filepath.Join(s.srcDir, "tls-cert"), filepath.Join(s.srcDir, "tls-key")
			writeFile(t, cert, string(selfSignedPEM(t, s.h.now.Add(90*24*3600*1e9))), 0o640)
			writeFile(t, key, "KEY-CONTENT-CANARY\n", 0o640)
			s.h.f.write(t, `{"token":{"expires":"`+s.h.now.Add(3600*1e9).UTC().Format("2006-01-02T15:04:05Z")+`"},"acl":{"roots":["@WS@"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`)
			s.show("LoadCredential=tls-cert:"+cert, "LoadCredential=tls-key:"+key)
			certPath, keyPath := "/run/credentials/"+svcUnit+"/tls-cert", "/run/credentials/"+svcUnit+"/tls-key"
			bad := "/run/credentials/" + svcUnit + "/" + tail
			if which == "CIRAK_TLS_CERT" {
				certPath = bad
			} else {
				keyPath = bad
			}
			s.h.show = strings.Replace(s.h.show, "CIRAK_LISTEN=127.0.0.1:8443", "CIRAK_LISTEN=127.0.0.1:8443 CIRAK_PUBLIC_ORIGIN=https://bridge.example CIRAK_PRINCIPAL=operator CIRAK_TLS_CERT="+certPath+" CIRAK_TLS_KEY="+keyPath, 1)
			code := s.run()
			out := s.h.all()
			if code != 2 || !strings.Contains(out, "is not a clean credential name") {
				t.Errorf("%s=%s: exit %d, an unclean TLS credential path was not refused:\n%s", which, bad, code, out)
			}
			if strings.Contains(out, "KEY-CONTENT-CANARY") {
				t.Errorf("%s=%s: key content printed", which, bad)
			}
		}
	}
}
