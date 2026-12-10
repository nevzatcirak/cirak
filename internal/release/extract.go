package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"strings"
)

// MaxBinaryBytes is the byte bound on the `cirak` member of an archive (ADR-032 item 2 step 3):
// the bound is on the member's own size, not only on a name check. A variable so a test can lower it.
var MaxBinaryBytes int64 = 128 << 20 // 128 MiB

// MaxTotalBytes bounds the declared sizes of all members together (#1075 N4): the per-member bound times maxMembers would
// otherwise let one archive make the client decompress about 8 GiB. A variable so a test can lower it.
var MaxTotalBytes int64 = 192 << 20 // 192 MiB

// maxMembers bounds the number of members an archive may have (a release archive has three or four).
const maxMembers = 64

// Extract reads a release archive (tar.gz) and returns the bytes of its single `cirak` member, a regular file.
// It refuses an absolute path, a `..` component, a symlink, a hardlink and a member over the byte
// bound, anywhere in the archive, not only where the member is named cirak; it refuses more than maxMembers
// members, a cirak that is not a regular file and a second cirak. Other regular files and directories
// (LICENSE, README.md) are permitted and skipped; only the cirak member is read.
func Extract(archive []byte) (binary []byte, err error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("release: the archive is not gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var out []byte
	var total int64
	for n := 0; ; n++ {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("release: the archive cannot be read: %w", err)
		}
		if n >= maxMembers {
			return nil, fmt.Errorf("release: the archive has more than %d members", maxMembers)
		}
		if err := checkEntry(hdr); err != nil {
			return nil, err
		}
		if hdr.Size > MaxBinaryBytes {
			return nil, fmt.Errorf("release: the member %q is %d bytes, over the %d bound", hdr.Name, hdr.Size, MaxBinaryBytes)
		}
		total += hdr.Size
		if total > MaxTotalBytes {
			return nil, fmt.Errorf("release: the members total more than %d bytes", MaxTotalBytes)
		}
		if hdr.Name != "cirak" {
			continue
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Size == 0 {
			return nil, errors.New("release: the cirak member is not a non-empty regular file")
		}
		if out != nil {
			return nil, errors.New("release: the archive has more than one cirak member")
		}
		data, err := io.ReadAll(io.LimitReader(tr, MaxBinaryBytes+1))
		if err != nil {
			return nil, fmt.Errorf("release: the cirak member cannot be read: %w", err)
		}
		if int64(len(data)) != hdr.Size {
			return nil, errors.New("release: the cirak member size does not match its header")
		}
		out = data
	}
	if out == nil {
		return nil, errors.New("release: the archive has no cirak member")
	}
	return out, nil
}

// checkEntry refuses an unsafe member: an absolute or `..`-containing name, a symlink or a hardlink.
func checkEntry(hdr *tar.Header) error {
	if strings.Contains(hdr.Name, "..") || strings.HasPrefix(hdr.Name, "/") || strings.HasPrefix(hdr.Name, `\`) {
		return fmt.Errorf("release: the archive has an unsafe member %q", hdr.Name)
	}
	switch hdr.Typeflag {
	case tar.TypeReg:
		return nil
	case tar.TypeSymlink:
		return fmt.Errorf("release: the archive has a symbolic link %q (refused)", hdr.Name)
	case tar.TypeLink:
		return fmt.Errorf("release: the archive has a hard link %q (refused)", hdr.Name)
	case tar.TypeDir:
		return nil
	default:
		return fmt.Errorf("release: the archive has a member %q of an unsupported type", hdr.Name)
	}
}
