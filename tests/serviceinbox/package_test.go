package serviceinbox_test

import (
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const unitPath = "../../ops/service-inbox/blue-inbox.service"

func read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestUserServiceContract(t *testing.T) {
	unit := string(read(t, unitPath))
	guide := string(read(t, "../../docs/service-inbox.md"))
	ru := string(read(t, "../../docs/service-inbox.ru.md"))
	commands := func(source string) []string {
		segments := strings.Split(source, "```")
		if len(segments)%2 != 1 || len(segments) < 17 {
			t.Fatal("missing example code blocks")
		}
		var examples []string
		for i := 1; i < len(segments); i += 2 {
			examples = append(examples, segments[i])
		}
		return examples
	}
	if strings.Join(commands(guide), "\n") != strings.Join(commands(ru), "\n") {
		t.Fatal("operator commands differ between locales")
	}
	for _, text := range []string{"insufficient_space", "space_check_failed", "unread_limit", "receipt_limit",
		"receiver_storage_unavailable", "next_receipt_expiry", "checkout_block", "receive_block", "--also-emulated",
		`--zig "$ZIG"`, `"$inbox" test -dir "$state"`, `-id FIRST_DELIVERY_ID -id SECOND_DELIVERY_ID`,
		`"$inbox" receipt -dir "$state" -id DELIVERY_ID`, "rotated_at", "earliest_expiry", "checked_at"} {
		if !strings.Contains(guide, text) || !strings.Contains(ru, text) {
			t.Fatal("missing localized operator instruction", text)
		}
	}
	for _, line := range []string{
		"Type=exec", "UMask=0077", "NoNewPrivileges=true", "Restart=on-failure", "LimitCORE=0",
		"ExecStart=%h/.local/bin/blue-inbox serve -dir %h/.local/state/blue-inbox",
		"WantedBy=default.target",
	} {
		if !strings.Contains(unit, "\n"+line+"\n") {
			t.Fatal("missing unit setting", line)
		}
	}
	if strings.Count(unit, "ExecStart") != 1 || strings.Contains(unit, "User=") || strings.Contains(unit, "sudo") {
		t.Fatal("expected a single foreground command under the existing user")
	}
	for _, text := range []string{"$HOME/.local/bin/blue-inbox", "$HOME/.local/state/blue-inbox",
		"-workspace svc-site -service site -receiver duty -port 19120", "systemctl --user",
		"blue-inbox-linux-amd64", "blue-inbox-linux-arm64", "sha256sum -c SHA256SUMS"} {
		if !strings.Contains(guide, text) {
			t.Fatal("missing operator guide item", text)
		}
	}
}

func checkExecutable(t *testing.T, path, arch string) {
	t.Helper()
	want := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}
	f, err := elf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.Type != elf.ET_EXEC || f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB || f.Machine != want[arch] {
		t.Fatal("unexpected ELF target", f.FileHeader)
	}
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP || p.Type == elf.PT_DYNAMIC {
			t.Fatal("expected a standalone Linux executable", p.Type)
		}
	}
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Path != "bluesoc/cmd/blue-inbox" || len(info.Deps) != 0 {
		t.Fatal("expected only the inbox and Go standard library", info.Path, len(info.Deps))
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	if settings["GOOS"] != "linux" || settings["GOARCH"] != arch || settings["CGO_ENABLED"] != "0" ||
		settings["-trimpath"] != "true" || settings["vcs.revision"] != "" {
		t.Fatal("unexpected build settings", settings)
	}
	t.Logf("%s %s %s static ELF64, CGO disabled", info.GoVersion, arch, f.Machine)
}

// Inspect both architectures without running foreign binaries or installing
// any files. The environment variable explicitly selects a newly built kit.
func TestLinuxKit(t *testing.T) {
	dir := os.Getenv("BLUE_TEST_INBOX_KIT")
	if dir == "" {
		t.Skip("set BLUE_TEST_INBOX_KIT to the new kit directory")
	}
	if !filepath.IsAbs(dir) {
		t.Fatal("an absolute kit directory is required")
	}
	files := map[string]string{
		"blue-inbox-linux-amd64": "", "blue-inbox-linux-arm64": "",
		"blue-inbox.service": unitPath,
		"README.md":          "../../docs/service-inbox.md",
		"README.ru.md":       "../../docs/service-inbox.ru.md",
		"LICENSE":            "../../LICENSE", "NOTICE": "../../NOTICE", "go.LICENSE": "../../third_party/go.LICENSE",
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != len(files)+1 {
		t.Fatal("unexpected kit contents", len(list))
	}
	for _, entry := range list {
		if !entry.Type().IsRegular() {
			t.Fatal("nonregular file in kit", entry.Name())
		}
	}
	manifest := string(read(t, filepath.Join(dir, "SHA256SUMS")))
	if !strings.HasSuffix(manifest, "\n") || strings.Count(manifest, "\n") != len(files) {
		t.Fatal("unexpected checksum count")
	}
	for name, ref := range files {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name)
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			digest := sha256.New()
			n, err := io.Copy(digest, f)
			if err != nil || n == 0 {
				t.Fatal("failed to read kit file", err)
			}
			line := fmt.Sprintf("%x  %s\n", digest.Sum(nil), name)
			if !strings.Contains("\n"+manifest, "\n"+line) {
				t.Fatal("checksum mismatch")
			}
			if ref != "" {
				if !bytes.Equal(read(t, ref), read(t, path)) {
					t.Fatal("package content differs from source")
				}
				return
			}
			fi, err := f.Stat()
			if err != nil || fi.Mode().Perm()&0100 == 0 {
				t.Fatal("missing executable bit")
			}
			checkExecutable(t, path, strings.TrimPrefix(name, "blue-inbox-linux-"))
		})
	}
}
