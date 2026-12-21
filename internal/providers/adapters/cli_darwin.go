package adapters

import (
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func verifyCLI(pin string) error {
	if len(pin) != sha256.Size*2 {
		return ErrConfig
	}
	if _, err := hex.DecodeString(pin); err != nil {
		return ErrConfig
	}
	for path := CLIExecutable; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil {
			return ErrUnavailable
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		// The Homebrew Cellar itself can be group-writable by macOS
		// administrators (gid 80). Require a private package subtree.
		adminCellar := ok && path == "/opt/homebrew/Cellar" && st.Gid == 80
		if !ok || (st.Uid != 0 && st.Uid != uint32(os.Geteuid())) ||
			info.Mode()&(0002|os.ModeSymlink|os.ModeSetuid|os.ModeSetgid) != 0 ||
			(info.Mode()&0020 != 0 && !adminCellar) {
			return ErrConfig
		}
		if path == CLIExecutable {
			if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Size() > 128<<20 {
				return ErrConfig
			}
		} else if !info.IsDir() {
			return ErrConfig
		}
		if path == "/" {
			break
		}
	}
	f, err := os.Open(CLIExecutable)
	if err != nil {
		return ErrUnavailable
	}
	defer f.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, io.LimitReader(f, (128<<20)+1)); err != nil || hex.EncodeToString(digest.Sum(nil)) != pin {
		return ErrConfig
	}
	info, err := buildinfo.Read(f)
	const module = "github.com/ollama/ollama"
	if err != nil || info.Path != module || info.Main.Path != module ||
		(info.Main.Version != "v0.35.0" && info.Main.Version != "v0.35.0+dirty") {
		return ErrConfig
	}
	return nil
}
