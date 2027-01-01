package archives

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// ARCHIVE-DOWNLOAD (task #2723, D213): the owner downloads one archived agent's export as one tar. The tar is built on the fly from the files of the export after the whole export verified
// (Verify, with the receipt of the RECORD, not of anything a request says), nothing is unpacked, interpreted or written to disk, and the file names, modes, owners and times in it are fixed.
// One download runs at a time in the Bridge.

// The closed words of a refused download.
var (
	ErrDownloadBusy       = errors.New("archives: a download is running")
	ErrDownloadUnverified = errors.New("archives: the archive does not verify")
	ErrDownloadTooBig     = errors.New("archives: the archive is over the bound")
	ErrDownloadBroken     = errors.New("archives: a file of the archive changed while it was read")
)

// manifest and fileEntry are the export's manifest (ADR-038 6.3), read here only to list the files in their order; wslife.Verify has already refused anything that is not exactly it.
type fileEntry struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Sha256 string `json:"sha256"`
}

type notKeptEntry struct {
	What  string `json:"what"`
	Count *int   `json:"count,omitempty"`
}

type manifest struct {
	FormatVersion int            `json:"formatVersion"`
	Workspace     string         `json:"workspace,omitempty"`
	Project       string         `json:"project,omitempty"` // a project's copy
	Layout        string         `json:"layout,omitempty"`
	CreatedAt     string         `json:"createdAt"`
	Files         []fileEntry    `json:"files"`
	NotKept       []notKeptEntry `json:"not_kept"`
}

var downloadSlot = make(chan struct{}, 1)

// Download is a verified archive ready to be sent. Close gives the one download slot back; it is safe to call twice.
type Download struct {
	// Name is the file name offered to the browser: built from cleaned fields of the record, never from a request.
	Name string
	// Size is the exact length of the tar.
	Size int64
	dir  string
	at   time.Time
	list []fileEntry
	man  []byte
	done bool
}

// tarSize is the exact size of the tar of the given sizes: a 512-byte header and the content padded to 512 for each, then the 1024-byte end.
func tarSize(sizes []int64) int64 {
	n := int64(1024)
	for _, s := range sizes {
		n += 512 + (s+511)/512*512
	}
	return n
}

// PrepareDownload takes the download slot, verifies the archive's export against the record's receipt, checks its size against maxBytes (the bound of an export) and returns what is needed to
// send it. It returns ErrDownloadBusy while another download runs, ErrDownloadUnverified for anything that does not verify and ErrDownloadTooBig for an archive over the bound.
func PrepareDownload(artifactDir string, a Archive, maxBytes int64) (*Download, error) {
	if !a.valid() {
		return nil, ErrDownloadUnverified
	}
	select {
	case downloadSlot <- struct{}{}:
	default:
		return nil, ErrDownloadBusy
	}
	d, err := prepare(artifactDir, a, maxBytes)
	if err != nil {
		<-downloadSlot
		return nil, err
	}
	return d, nil
}

func prepare(artifactDir string, a Archive, maxBytes int64) (*Download, error) {
	dir := a.Dir(artifactDir)
	if err := wslife.CheckArtifactDir(artifactDir); err != nil {
		return nil, ErrDownloadUnverified
	}
	if err := verifyFolder(a, dir); err != nil {
		return nil, ErrDownloadUnverified
	}
	mp := filepath.Join(dir, "manifest.json")
	raw, err := os.ReadFile(mp)
	if err != nil {
		return nil, ErrDownloadUnverified
	}
	if h := sha256.Sum256(raw); hex.EncodeToString(h[:]) != a.Receipt {
		return nil, ErrDownloadUnverified
	}
	var m manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, ErrDownloadUnverified
	}
	at, err := time.Parse(wslife.StampLayout, a.Stamp)
	if err != nil {
		return nil, ErrDownloadUnverified
	}
	sizes := []int64{int64(len(raw))}
	var total = int64(len(raw))
	for _, f := range m.Files {
		if len(f.Name) > 100 { // a name that does not fit a ustar header: refused, not cut
			return nil, ErrDownloadUnverified
		}
		sizes = append(sizes, f.Size)
		total += f.Size
	}
	if maxBytes > 0 && total > maxBytes {
		return nil, ErrDownloadTooBig
	}
	return &Download{Name: a.fileName(), Size: tarSize(sizes), dir: dir, at: at.UTC(), list: m.Files, man: raw}, nil
}

// Close gives the download slot back.
func (d *Download) Close() {
	if d == nil || d.done {
		return
	}
	d.done = true
	<-downloadSlot
}

// Send writes the tar: the manifest, then each file in the manifest's order. Each file is opened without following a link, must be a regular file of the listed size, and is hashed as it is
// copied; a file whose hash is not the listed one breaks the stream with ErrDownloadBroken (the length was promised, so the client sees a short tar, never a complete wrong one).
func (d *Download) Send(w io.Writer) error {
	tw := tar.NewWriter(w)
	put := func(name string, size int64) error {
		return tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: d.at, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR})
	}
	if err := put("manifest.json", int64(len(d.man))); err != nil {
		return err
	}
	if _, err := tw.Write(d.man); err != nil {
		return err
	}
	for _, f := range d.list {
		if err := d.sendFile(tw, put, f); err != nil {
			return err
		}
	}
	return tw.Close()
}

func (d *Download) sendFile(tw *tar.Writer, put func(string, int64) error, f fileEntry) error {
	fh, err := os.OpenFile(filepath.Join(d.dir, f.Name), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return ErrDownloadBroken
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() != f.Size {
		return ErrDownloadBroken
	}
	if err := put(f.Name, f.Size); err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tw, h), io.LimitReader(fh, f.Size))
	if err != nil {
		return err
	}
	if n != f.Size || hex.EncodeToString(h.Sum(nil)) != f.Sha256 {
		return ErrDownloadBroken
	}
	return nil
}

// fileName is the name offered to the browser, built from the cleaned fields of the archive.
func (a Archive) fileName() string {
	switch a.Kind {
	case KindWorkspace:
		return "cirak-" + a.Workspace + "-" + a.Stamp + ".tar"
	case KindProject:
		return "cirak-project-" + a.Project + "-" + a.Stamp + ".tar"
	}
	return "cirak-" + a.Project + "-" + a.Agent + "-" + a.Stamp + ".tar"
}

var (
	errDownloadShape = errors.New("archives: the folder is not an archive of its shape")
	fileNameOK       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)
