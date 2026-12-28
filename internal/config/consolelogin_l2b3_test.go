package config

import (
	"net"
	"testing"
)

// LOGIN-L2b-3 (task #2262, D161 item 5): which addresses the console may call as a provider, and what the settings of the console's own file add to the digest.

func TestOnlyAPublicAddressIsAProviderAddress(t *testing.T) {
	no := []string{"127.0.0.1", "127.255.255.254", "10.0.0.1", "172.16.0.1", "172.31.255.255", "192.168.1.1", "169.254.169.254", "100.64.0.1", "100.127.255.255", "0.0.0.0", "0.1.2.3", "198.18.0.1", "198.19.255.255",
		"192.0.0.1", "224.0.0.1", "240.0.0.1", "255.255.255.255", "::1", "::", "fe80::1", "fc00::1", "fd12:3456::1", "ff02::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "64:ff9b::7f00:1", "64:ff9b::a00:1", "2002:7f00:1::", "2002:a00:1::"}
	for _, s := range no {
		if PublicIP(net.ParseIP(s)) {
			t.Errorf("%s was taken for a public address", s)
		}
	}
	yes := []string{"8.8.8.8", "1.1.1.1", "93.184.216.34", "172.32.0.1", "100.63.255.255", "100.128.0.1", "198.17.255.255", "198.20.0.1", "2606:4700:4700::1111", "64:ff9b::808:808", "2002:808:808::"}
	for _, s := range yes {
		if !PublicIP(net.ParseIP(s)) {
			t.Errorf("%s was refused", s)
		}
	}
	if PublicIP(nil) {
		t.Error("nil is not an address")
	}
}

func TestAnIssuerWhoseHostIsAPrivateAddressOrLocalhostIsRefused(t *testing.T) {
	for _, s := range []string{"https://127.0.0.1", "https://10.1.2.3/realms/a", "https://[::1]", "https://[fd00::1]/x", "https://localhost", "https://LOCALHOST", "https://localhost.", "https://a.localhost", "https://169.254.169.254", "https://[::ffff:10.0.0.1]"} {
		if CheckIssuerAddress(s) == nil {
			t.Errorf("%s was accepted", s)
		}
	}
	for _, s := range []string{"https://id.example.test", "https://keycloak.example.test/realms/a", "https://8.8.8.8", "https://[2606:4700:4700::1111]"} {
		if err := CheckIssuerAddress(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
}

func TestTheSecretIdIsPartOfTheDigestOnlyWhenThereIsOne(t *testing.T) {
	p := ConsoleLoginProvider{Issuer: "https://id.example.test", ClientID: "c", ClientSecretFile: "/s", Identities: []ConsoleLoginIdentity{{Sub: "a"}}}
	base := p.Digest()
	p2 := p
	p2.SecretID = "00000000000000000000000000000001"
	p3 := p
	p3.SecretID = "00000000000000000000000000000002"
	if p2.Digest() == base || p2.Digest() == p3.Digest() {
		t.Fatal("a new secret must be a new digest")
	}
	if p.Digest() != base {
		t.Fatal("unstable")
	}
}

func TestOneValidatorForBothSources(t *testing.T) {
	good := ConsoleLoginProvider{Issuer: "https://id.example.test", ClientID: "c", ClientSecretFile: "/s", Identities: []ConsoleLoginIdentity{{Sub: "a"}}}
	if err := ValidateConsoleLoginProvider(good); err != nil {
		t.Fatal(err)
	}
	for name, mod := range map[string]func(*ConsoleLoginProvider){
		"http issuer": func(p *ConsoleLoginProvider) { p.Issuer = "http://id.example.test" },
		"client id":   func(p *ConsoleLoginProvider) { p.ClientID = "" },
		"secret path": func(p *ConsoleLoginProvider) { p.ClientSecretFile = "rel" },
		"no identity": func(p *ConsoleLoginProvider) { p.Identities = nil },
		"duplicate":   func(p *ConsoleLoginProvider) { p.Identities = []ConsoleLoginIdentity{{Sub: "a"}, {Sub: "a"}} },
	} {
		p := good
		mod(&p)
		if ValidateConsoleLoginProvider(p) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// FIX-2269 (reviews #2271 P3-1 and #2272 P3-2): the address list is an allow-list, and a number is not a name.

func TestTheAddressListIsAnAllowListSoARangeNobodyListedIsNeverPublic(t *testing.T) {
	no := []string{"::a00:1", "::7f00:1", "::ffff:0:a00:1", "64:ff9b:1::a00:1", "2001::1", "2001:0:4136:e378:8000:63bf:3fff:fdd2", "2001:1::1", "2001:db8::1", "3fff::1", "5f00::1", "fec0::1", "100::1", "fe80::1", "fc00::1", "ff02::1", "4000::1", "8000::1",
		"192.0.2.1", "198.51.100.7", "203.0.113.9", "192.88.99.1", "192.0.0.8", "255.255.255.255", "2002:c000:201::1"}
	for _, s := range no {
		if PublicIP(net.ParseIP(s)) {
			t.Errorf("%s was taken for a public address", s)
		}
	}
	for _, s := range []string{"2a00:1450:4001::1", "2600:1f18::1", "2001:4860:4860::8888", "2001:200::1", "2606:4700:4700::1111", "64:ff9b::808:808", "8.8.8.8", "2002:808:808::"} {
		if !PublicIP(net.ParseIP(s)) {
			t.Errorf("%s was refused", s)
		}
	}
}

func TestAnIssuerThatIsANumberIsRefusedAtTheWrite(t *testing.T) {
	for _, s := range []string{"https://127.1", "https://0x7f000001", "https://2130706433", "https://017700000001", "https://0x7f.0.0.1", "https://1.2.3", "https://10.1"} {
		if CheckIssuerAddress(s) == nil {
			t.Errorf("%s was accepted", s)
		}
	}
	for _, s := range []string{"https://id.example.test", "https://a1.example.test", "https://1password.example.test", "https://x.0x.example.test"} {
		if err := CheckIssuerAddress(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
}

func TestAllowedDialLetsAnOperatorsPrivateProviderInAndNeverALinkLocalOne(t *testing.T) {
	for _, s := range []string{"10.0.0.5", "192.168.1.9", "172.16.3.4", "127.0.0.1", "::1", "fd12::1", "100.64.1.1"} {
		if AllowedDial(net.ParseIP(s), false) || !AllowedDial(net.ParseIP(s), true) {
			t.Errorf("%s", s)
		}
	}
	for _, s := range []string{"169.254.169.254", "fe80::1", "0.0.0.0", "::", "224.0.0.1", "ff02::1", "240.0.0.1", "192.0.2.1"} {
		if AllowedDial(net.ParseIP(s), true) {
			t.Errorf("%s was allowed to an operator's provider", s)
		}
	}
	if !AllowedDial(net.ParseIP("8.8.8.8"), false) || AllowedDial(nil, true) {
		t.Error("public or nil")
	}
}
