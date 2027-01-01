package recorder

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// Each independent shard limits directory scans on slower recording hosts.
// At most 256 MiB in 8192 headers, without a catalog, boot scan or open files.
const (
	headerShards  = 64
	shardBytes    = 4 << 20
	shardEntries  = 128
	maxDiskHeader = 512 << 10
)

type headerStore struct {
	dir                                  string
	hits, writesCount, errors, evictions atomic.Uint64
}

// All names are derived locally. Never place sidecars in the camera tree or
// follow a cache-directory symlink. The configured data directory is trusted.
func privateDirectory(dir string, create bool) bool {
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return false
		}
	}
	st, err := os.Lstat(dir)
	return err == nil && st.IsDir() && (runtime.GOOS == "windows" || st.Mode().Perm()&0077 == 0)
}

func headerPrefix(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return hex.EncodeToString(sum[:8]) + "-"
}

func (s *headerStore) file(path string) string {
	h := sha256.Sum256([]byte(path))
	return filepath.Join(s.dir, fmt.Sprintf("%02x", h[0]%headerShards),
		headerPrefix(filepath.Dir(filepath.Dir(path)))+hex.EncodeToString(h[:16])+".idx")
}

func regularHeader(st os.FileInfo) bool {
	return st.Mode().IsRegular() && st.Size() > sha256.Size && st.Size() <= sha256.Size+maxDiskHeader
}

func headerDigest(identity [32]byte, header []byte) []byte {
	h := sha256.New()
	h.Write(identity[:])
	h.Write(header)
	return h.Sum(nil)
}

// The checksum binds the complete header to the opened file's identity,
// length and timestamps. Never serve a truncated, stale or corrupt entry.
func (s *headerStore) load(e playbackEntry) []byte {
	file := s.file(e.path)
	if !privateDirectory(s.dir, false) || !privateDirectory(filepath.Dir(file), false) {
		return nil
	}
	st, err := os.Lstat(file)
	if err != nil || !regularHeader(st) {
		return nil
	}
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(st, opened) {
		return nil
	}
	buf := make([]byte, st.Size())
	if _, err := io.ReadFull(f, buf); err != nil {
		return nil
	}
	header := buf[sha256.Size:]
	if !bytes.Equal(buf[:sha256.Size], headerDigest(e.identity, header)) {
		return nil
	}
	box, _, rest, ok := splitBox(header)
	if !ok || box != "ftyp" {
		return nil
	}
	box, _, rest, ok = splitBox(rest)
	if !ok || box != "moov" || len(rest) != 8 || string(rest[4:]) != "mdat" || int64(binary.BigEndian.Uint32(rest)) != e.file.Size()+8 {
		return nil
	}
	s.hits.Add(1)
	return header
}

// Only the cache worker writes files, using a private staging file and
// rename. Evict before writing so even the staging bytes fit the budget.
func (s *headerStore) save(e playbackEntry) {
	if len(e.header) == 0 || len(e.header) > maxDiskHeader || e.active {
		return
	}
	st, err := os.Lstat(e.path)
	if err != nil || !os.SameFile(e.file, st) || st.Size() != e.file.Size() || !st.ModTime().Equal(e.file.ModTime()) {
		return
	}
	dest := s.file(e.path)
	dir := filepath.Dir(dest)
	if !privateDirectory(s.dir, false) || !privateDirectory(dir, true) || !s.makeRoom(dir, len(e.header)+sha256.Size) {
		s.errors.Add(1)
		return
	}
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		s.errors.Add(1)
		return
	}
	_, err = f.Write(headerDigest(e.identity, e.header))
	if err == nil {
		_, err = f.Write(e.header)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), dest)
	}
	if err != nil {
		os.Remove(f.Name())
		s.errors.Add(1)
		return
	}
	s.writesCount.Add(1)
}

func (s *headerStore) makeRoom(dir string, need int) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	var old []os.FileInfo
	for _, d := range entries {
		if !d.Type().IsRegular() {
			continue
		}
		if strings.HasPrefix(d.Name(), ".pending-") {
			if os.Remove(filepath.Join(dir, d.Name())) != nil {
				return false
			}
			continue
		}
		if !strings.HasSuffix(d.Name(), ".idx") {
			continue
		}
		info, err := d.Info()
		if err != nil {
			return false
		}
		need += int(info.Size())
		old = append(old, info)
	}
	if need <= shardBytes && len(old) < shardEntries {
		return true
	}
	sort.Slice(old, func(i, j int) bool { return old[i].ModTime().Before(old[j].ModTime()) })
	for len(old) > 0 && (need > shardBytes || len(old) >= shardEntries) {
		if os.Remove(filepath.Join(dir, old[0].Name())) != nil {
			return false
		}
		need -= int(old[0].Size())
		old = old[1:]
		s.evictions.Add(1)
	}
	return need <= shardBytes
}

// Drop files belonging to a pruned day even if they predate this process.
func (s *headerStore) removeDay(day string) {
	if !privateDirectory(s.dir, false) {
		return
	}
	prefix := headerPrefix(day)
	for n := 0; n < headerShards; n++ {
		dir := filepath.Join(s.dir, fmt.Sprintf("%02x", n))
		if !privateDirectory(dir, false) {
			continue
		}
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			if strings.HasPrefix(f.Name(), prefix) && strings.HasSuffix(f.Name(), ".idx") && f.Type().IsRegular() {
				os.Remove(filepath.Join(dir, f.Name()))
			}
		}
	}
}

// Ignore recent writes and files still open for append.
const playbackSettle = 18 * time.Second
