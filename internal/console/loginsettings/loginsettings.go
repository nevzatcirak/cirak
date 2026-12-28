// Package loginsettings is the settings file of the console's OIDC provider that the console itself writes (LOGIN-L2b-3, D141, D161 item 1): the issuer, the client ID, the identities, and
// beside it, in a file of its own, the client secret. The settings file holds NO secret: only a random id of the secret that was written, so that a new secret is a change of the settings
// (the provider is draft again) without the id telling anything of it. The secret is write-only: it goes in through one request, is written 0600 and is never read back into an answer, a log, an
// audit line, a page or an error.
//
// It is the second source of the provider: the first is `console.login_providers`. They are never both in force (ErrTwoSources).
package loginsettings

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/config"
)

// MaxFile bounds the settings file.
const MaxFile = 4096

// The closed refusals. None carries a path, a value or a provider's text.
var (
	ErrFile       = errors.New("login_settings_file")      // the settings file is not one of this version, is over the bound, is a link or is not private
	ErrInput      = errors.New("login_settings_input")     // a value of the request is not valid
	ErrNoSecret   = errors.New("login_settings_no_secret") // the first settings need a client secret
	ErrIssuer     = errors.New("login_settings_issuer")    // the issuer is not an https URL, or its host is an address the console must not call
	ErrTwoSources = errors.New(TwoSourcesMessage)          // console.login_providers is set as well as the settings file
)

// TwoSourcesMessage is the sentence `cirak config check` and the start give when both sources are set: it names both, and says how a person moves from the key to the file.
const TwoSourcesMessage = "console.login_providers and console.login_settings_file both name the sign-in provider, and only one source may: the settings written by the console are in " +
	"console.login_settings_file, so remove console.login_providers from the config (and restart), then enter the issuer, the client ID and the client secret on the Sign-in page (the secret is " +
	"written again there: the old client secret file is not read any more and may be deleted)"

// SecretPath is where the client secret is kept: beside the settings file, in a file of its own.
func SecretPath(settings string) string { return settings + ".secret" }

// File is the content of the settings file.
type File struct {
	Version    int                           `json:"version"`
	Issuer     string                        `json:"issuer"`
	ClientID   string                        `json:"client_id"`
	SecretID   string                        `json:"secret_id"`
	Identities []config.ConsoleLoginIdentity `json:"identities"`
}

var secretIDRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// secretRE: the characters of a client secret the console accepts (what the providers issue); 8 to 256 of them. A character that JSON would escape is not among them, so the body of the
// request needs no escape (the strict decoder refuses one).
var secretRE = regexp.MustCompile(`^[A-Za-z0-9._~+/=:@-]{8,256}$`)

// ValidSecret says whether s has the shape of a client secret the console accepts.
func ValidSecret(s string) bool { return secretRE.MatchString(s) }

// Provider is the provider the file says, with its secret file; it checks every value as the key does.
func (f File) Provider(settingsPath string) (config.ConsoleLoginProvider, error) {
	p := config.ConsoleLoginProvider{Issuer: f.Issuer, ClientID: f.ClientID, ClientSecretFile: SecretPath(settingsPath), Identities: f.Identities, SecretID: f.SecretID}
	if f.Version != 1 || !secretIDRE.MatchString(f.SecretID) || config.ValidateConsoleLoginProvider(p) != nil || config.CheckIssuerAddress(f.Issuer) != nil {
		return config.ConsoleLoginProvider{}, ErrFile
	}
	return p, nil
}

// Read reads the settings file as the gate and `cirak config check` do: present=false when there is none (the first setup has not been made). A file that is a link, not a regular file,
// not private (any group or other bit), over the bound or not exactly of this version is ErrFile: an unreadable file is never read as settings. The owner and the directory chain are the place
// check's (CheckPlace).
func Read(path string) (p config.ConsoleLoginProvider, present bool, err error) {
	if path == "" {
		return config.ConsoleLoginProvider{}, false, nil
	}
	fd, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return config.ConsoleLoginProvider{}, false, nil
	}
	if err != nil {
		return config.ConsoleLoginProvider{}, true, ErrFile
	}
	defer fd.Close()
	fi, err := fd.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 || fi.Size() > MaxFile {
		return config.ConsoleLoginProvider{}, true, ErrFile
	}
	b, err := io.ReadAll(io.LimitReader(fd, MaxFile+1))
	if err != nil || len(b) > MaxFile {
		return config.ConsoleLoginProvider{}, true, ErrFile
	}
	if config.HasDuplicateJSONKey(b) || !exactKeys(b) { // encoding/json would keep the last of two equal keys and match a key in any case
		return config.ConsoleLoginProvider{}, true, ErrFile
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var f File
	if dec.Decode(&f) != nil {
		return config.ConsoleLoginProvider{}, true, ErrFile
	}
	if _, err := dec.Token(); err != io.EOF {
		return config.ConsoleLoginProvider{}, true, ErrFile
	}
	p, err = f.Provider(path)
	return p, true, err
}

// exactKeys says the keys of the file are exactly those of File, written as they are here (and those of an identity, sub and name).
func exactKeys(b []byte) bool {
	var top map[string]json.RawMessage
	if json.Unmarshal(b, &top) != nil || top == nil {
		return false
	}
	for k, v := range top {
		switch k {
		case "version", "issuer", "client_id", "secret_id":
		case "identities":
			var ids []map[string]json.RawMessage
			if json.Unmarshal(v, &ids) != nil {
				return false
			}
			for _, id := range ids {
				for ik := range id {
					if ik != "sub" && ik != "name" {
						return false
					}
				}
			}
		default:
			return false
		}
	}
	return true
}

// Input is what a person enters. ClientSecret is empty when the secret is left as it is (only after the first setup).
type Input struct {
	Issuer, ClientID, ClientSecret, Sub, Name string
}

// Plan is a change that is ready to be written: the file, the secret (nil: the secret file is left), and the provider it makes.
type Plan struct {
	File   File
	Secret []byte
}

// Provider is the provider the plan makes.
func (p Plan) Provider(settingsPath string) (config.ConsoleLoginProvider, error) {
	return p.File.Provider(settingsPath)
}

// Prepare checks the input and makes the plan. existing is the file now (present=false: the first setup, which needs a secret; a changed issuer needs one too).
func Prepare(in Input, existing config.ConsoleLoginProvider, present bool) (Plan, error) {
	if !config.ValidConsoleLoginIssuer(in.Issuer) {
		return Plan{}, ErrIssuer
	}
	if config.CheckIssuerAddress(in.Issuer) != nil {
		return Plan{}, ErrIssuer
	}
	id := config.ConsoleLoginIdentity{Sub: in.Sub, Name: in.Name}
	f := File{Version: 1, Issuer: in.Issuer, ClientID: in.ClientID, Identities: []config.ConsoleLoginIdentity{id}}
	switch {
	case in.ClientSecret != "":
		if !secretRE.MatchString(in.ClientSecret) {
			return Plan{}, ErrInput
		}
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			return Plan{}, ErrFile
		}
		f.SecretID = hex.EncodeToString(raw)
	case present && existing.Issuer == in.Issuer:
		f.SecretID = existing.SecretID
	case present: // the issuer changed: the secret that is kept is the old issuer's, and it must never be sent to another one (review #2272 P3-1)
		return Plan{}, ErrNoSecret
	default:
		return Plan{}, ErrNoSecret
	}
	if _, err := f.Provider("/x"); err != nil {
		return Plan{}, ErrInput
	}
	pl := Plan{File: f}
	if in.ClientSecret != "" {
		pl.Secret = []byte(in.ClientSecret)
	}
	return pl, nil
}

var writeMu sync.Mutex

// Commit writes the plan: the secret file first (when there is a new secret), then the settings file, each whole and atomic (a private temporary file in the same directory, synced, renamed).
// A failure between the two leaves the new secret with the old settings; the state was made draft before either was written, so nothing signs in with the mixture.
func Commit(path string, p Plan) error {
	writeMu.Lock()
	defer writeMu.Unlock()
	if p.Secret != nil {
		if err := atomicWrite(SecretPath(path), append(append([]byte{}, p.Secret...), '\n')); err != nil {
			return ErrFile
		}
	}
	b, err := json.Marshal(p.File)
	if err != nil {
		return ErrFile
	}
	if err := atomicWrite(path, append(b, '\n')); err != nil {
		return ErrFile
	}
	return nil
}

func atomicWrite(path string, b []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".login-settings-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
