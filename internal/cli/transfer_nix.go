package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"nixmug/internal/console"
	"nixmug/internal/nix"
)

func transferOutputs(state lockState) []string {
	seen := map[string]bool{}
	for _, rec := range state.Packages {
		seen[rec.Output] = true
	}
	return sortedKeys(seen)
}

// Previous transfer keys are scoped to their original imports. A second
// move must sign local builds again, even if the first signature remains.
func needsTransferSignature(ca string, signatures []string) bool {
	return ca == "" && !slices.ContainsFunc(signatures, func(s string) bool {
		return strings.HasPrefix(s, "cache.nixos.org-")
	})
}

// Nix resolves the transitive closure once for the complete set of outputs.
// NAR sizes include shared dependencies once, before cache compression.
func closureSize(outputs []string) (int64, int, error) {
	if len(outputs) == 0 {
		return 0, 0, nil
	}
	args := []string{"path-info", "--offline", "--recursive", "--json"}
	raw, err := nix.Command(append(append(slices.Clone(args), "--json-format", "1"), outputs...)...).Output()
	if err != nil {
		// Earlier Nix releases only support the original JSON schema.
		raw, err = nix.Command(append(args, outputs...)...).Output()
	}
	if err != nil {
		return 0, 0, fmt.Errorf("cannot inspect the local Nix closure: %w", err)
	}
	type entry struct {
		NarSize    int64    `json:"narSize"`
		Signatures []string `json:"signatures"`
		CA         string   `json:"ca"`
	}
	var records map[string]entry
	if json.Unmarshal(raw, &records) != nil || len(records) == 0 {
		return 0, 0, errors.New("cannot read Nix path sizes")
	}
	var size int64
	unsigned := 0
	for _, info := range records {
		size += info.NarSize
		if needsTransferSignature(info.CA, info.Signatures) {
			unsigned++
		}
	}
	return size, unsigned, nil
}

// Sign only a copy in the file cache. The private key never enters the
// bundle or the user's store and is removed before the export is published.
func exportClosure(dir string, outputs []string, sign bool) (publicKey string, err error) {
	if len(outputs) == 0 {
		return "", nil
	}
	if !sign {
		return "", copyClosure(dir, outputs, true, "")
	}
	f, err := os.CreateTemp("", "nixmug-transfer-")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.Remove(f.Name())) }()
	name := filepath.Base(f.Name())
	gen := nix.Command("key", "generate-secret", "--key-name", name)
	gen.Stdout = f
	if err := gen.Run(); err != nil {
		f.Close()
		return "", fmt.Errorf("cannot generate the transfer signing key: %w", err)
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return "", err
	}
	pub := nix.Command("key", "convert-secret-to-public")
	pub.Stdin = f
	b, err := pub.Output()
	err = errors.Join(err, f.Close())
	if err != nil {
		return "", err
	}
	key := string(bytes.TrimSpace(b))
	if !validTransferKey(key) {
		return "", errors.New("unexpected Nix transfer key")
	}
	if err := copyClosure(dir, outputs, true, f.Name()); err != nil {
		return "", err
	}
	return key, nil
}

func validTransferKey(key string) bool {
	name, data, ok := strings.Cut(key, ":")
	if !ok || !strings.HasPrefix(name, "nixmug-transfer-") || !validCommand(name) || len(data) != 44 || strings.ContainsAny(data, "\r\n") {
		return false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(data)
	return err == nil && len(raw) == 32
}

func restrictedStore() bool {
	var store struct{ Trusted *bool }
	b, err := nix.Command("store", "info", "--json").Output()
	return err == nil && json.Unmarshal(b, &store) == nil && store.Trusted != nil && !*store.Trusted
}

// Print only for an export whose digest came from the user. An administrator
// can import the signed cache in their own shell. Never elevate the CLI.
func cacheImportHint(dir, key string) {
	if !validTransferKey(key) {
		return
	}
	cache := url.URL{Scheme: "file", Path: filepath.Join(dir, "nix-cache")}
	fmt.Fprintln(os.Stderr, "If Nix rejects the signing key, a trusted administrator can verify the source digest and import only the cache:")
	fmt.Fprintf(os.Stderr, "  nix --extra-experimental-features nix-command copy --offline --all --from %s --option extra-trusted-public-keys %s\n", console.ShellQuote(cache.String()), console.ShellQuote(key))
	fmt.Fprintln(os.Stderr, "Then retry mug sync --from as your normal user. Do not run mug as root.")
}

func copyClosure(dir string, outputs []string, exporting bool, key string) error {
	if len(outputs) == 0 {
		return nil
	}
	cache := url.URL{Scheme: "file", Path: filepath.Join(dir, "nix-cache")}
	direction := "--from"
	args := []string{"copy", "--offline", "--quiet"}
	if exporting {
		direction = "--to"
		q := url.Values{"compression": {"zstd"}}
		if key != "" {
			q.Set("secret-key", key)
		}
		cache.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20")
	} else if key != "" {
		if !validTransferKey(key) {
			return errors.New("invalid transfer key")
		}
		args = append(args, "--option", "extra-trusted-public-keys", key)
	}
	args = append(args, direction, cache.String())
	cmd := nix.Command(append(args, outputs...)...)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if !exporting && key != "" {
			return fmt.Errorf("Nix could not import the verified cache. The destination daemon may require an administrator to authorize a signing key: %w", err)
		}
		return fmt.Errorf("could not copy the exact Nix closure. Check disk space, available paths and trusted signatures: %w", err)
	}
	return nil
}

// Verify the cache itself even if this Mac already has some store paths.
// Nix still checks its own signatures when accepting paths from the cache.
func cacheDigest(dir string) (string, error) {
	h := sha256.New()
	root := filepath.Join(dir, "nix-cache")
	count := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || !d.Type().IsRegular() || !safeInventoryText(rel) {
			return errors.New("unexpected cache entry")
		}
		if d.Name() == ".DS_Store" {
			return nil
		}
		digest, err := transferFile(path, "")
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s  %s\n", digest, rel)
		count++
		return nil
	})
	if err != nil {
		return "", err
	}
	if count == 0 {
		return "", errors.New("empty Nix cache")
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Pin the recorded store path directly, including aliases and split outputs.
// A compact export may rebuild a pinned nixpkgs revision if the exact output
// is unavailable. Never accept a different output from a mutable source.
func realizeTransfer(paths userPaths, name string, record packageRecord, compact bool) (packageRecord, error) {
	if compact {
		if _, err := os.Stat(record.Output); errors.Is(err, os.ErrNotExist) && record.Source != record.Output {
			built, err := rebuildRecordedPackage(paths, name, record)
			if err != nil {
				return record, err
			}
			if !slices.Equal(built.Commands, record.Commands) {
				return record, errors.Join(errors.New("rebuilt command list changed"), forgetRoot(paths, built.Root, built.Output))
			}
			return built, nil
		}
	}
	root, err := uniqueRootName(paths, name, record.Revision)
	if err != nil {
		return record, err
	}
	record.Root = root
	link := packageRootForRecord(paths, record)
	args := []string{"build", "--out-link", link, record.Output}
	if !compact {
		args = append(args, "--offline")
	}
	cmd := nix.Command(args...)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return record, fmt.Errorf("could not pin %s. A full export may be required: %w", name, err)
	}
	actual, err := os.Readlink(link)
	if err != nil || actual != record.Output {
		return record, errors.New("Nix returned a different output")
	}
	if !matchesRecordedCommands(record) {
		return record, errors.Join(errors.New("command list differs from the portable lock"), forgetRoot(paths, root, actual))
	}
	return record, nil
}

func matchesRecordedCommands(record packageRecord) bool {
	commands, err := packageCommands(record.Output)
	if err != nil {
		return false
	}
	if record.Alias != "" {
		return slices.Contains(commands, record.MainProgram)
	}
	return slices.Equal(commands, record.Commands)
}

// A transfer may contain multi-gigabyte disk images. Stream each file once,
// hashing the same bytes that go to the destination. Never replace a file.
func transferFile(src, dest string) (string, error) {
	f, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("expected a regular file: %s", src)
	}
	h := sha256.New()
	var out *os.File
	var writer io.Writer = h
	if dest != "" {
		out, err = os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			return "", err
		}
		writer = io.MultiWriter(out, h)
	}
	n, err := io.Copy(writer, f)
	if out != nil {
		err = errors.Join(err, out.Close())
	}
	if err != nil {
		return "", err
	}
	if n != st.Size() {
		return "", errors.New("file changed during transfer")
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func portableState(state lockState) (lockState, []string, error) {
	next := cloneState(state)
	next.Version = lockVersion
	var pinned []string
	for _, name := range sortedNames(state.Packages) {
		rec := state.Packages[name]
		if !storePathPattern.MatchString(rec.Output) {
			return lockState{}, nil, fmt.Errorf("%s has no transferable Nix output", name)
		}
		// The destination has no access to a local flake checkout or npm link.
		if strings.HasPrefix(rec.Source, "path:") {
			rec.Source = rec.Output
			pinned = append(pinned, name)
		}
		rec.Previous, rec.Migration = nil, nil
		rec.Root = name + "-" + rec.Revision
		next.Packages[name] = rec
	}
	return next, pinned, validateState(next)
}
