package standalone

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// .zmb archive layout:
//
//	magic   "ZMB1" (4 bytes)
//	header  uint32 length + JSON header (version, salt, nonce, iterations)
//	body    AES-256-GCM ciphertext of a zip archive containing manifest.json + files
//	tag     16-byte GCM authentication tag appended by Seal
const zmbMagic = "ZMB1"

var (
	ErrZMBWrongPassphrase = errors.New("zmb_wrong_passphrase")
	ErrZMBCorrupt         = errors.New("zmb_corrupt")
	ErrZMBTruncated       = errors.New("zmb_truncated")
)

const zmbPBKDF2Iterations = 210000

type zmbHeader struct {
	Version          int    `json:"version"`
	Salt             string `json:"salt"`
	Nonce            string `json:"nonce"`
	Iterations       int    `json:"iterations"`
	CiphertextLength int    `json:"ciphertext_length"`
}

type zmbManifest struct {
	CreatedAt string            `json:"created_at"`
	Files     map[string]string `json:"files"` // path -> sha256 hex
}

// BackupEncrypted writes a versioned, authenticated encrypted archive of the
// data directory's catalog.db and master.key to outFile.
func (a *App) BackupEncrypted(ctx context.Context, outFile, passphrase string) error {
	if a == nil || a.store == nil {
		return errors.New("catalog_unavailable")
	}
	if strings.TrimSpace(passphrase) == "" {
		return errors.New("zmb_passphrase_required")
	}
	outFile, err := filepath.Abs(strings.TrimSpace(outFile))
	if err != nil || strings.TrimSpace(outFile) == "" {
		return errors.New("zmb_output_invalid")
	}
	temporary := outFile + ".tmp-" + catalogRandomSuffix()
	defer os.Remove(temporary)

	files := map[string][]byte{}
	// VACUUM INTO produces a consistent snapshot without copying a live WAL.
	snapshot := filepath.Join(os.TempDir(), "zamap-zmb-"+catalogRandomSuffix()+".db")
	defer os.Remove(snapshot)
	query := `VACUUM INTO '` + strings.ReplaceAll(filepath.ToSlash(snapshot), "'", "''") + `'`
	if _, err := a.store.DB.ExecContext(ctx, query); err != nil {
		return fmt.Errorf("zmb_catalog_failed: %w", err)
	}
	snapshotBytes, err := os.ReadFile(snapshot)
	if err != nil {
		return err
	}
	files["catalog.db"] = snapshotBytes
	keyBytes, err := os.ReadFile(filepath.Join(a.cfg.DataDir, "master.key"))
	if err != nil {
		return err
	}
	files["master.key"] = keyBytes

	payload, err := buildZMBPayload(files)
	if err != nil {
		return err
	}
	encrypted, err := sealZMB(payload, passphrase)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outFile), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(temporary, encrypted, 0o600); err != nil {
		return err
	}
	return replaceFile(temporary, outFile)
}

// RestoreEncrypted decrypts inFile, verifies every manifest hash, and only
// then atomically replaces catalog.db + master.key inside dataDir.
func RestoreEncrypted(inFile, dataDir, passphrase string) error {
	inFile, err := filepath.Abs(strings.TrimSpace(inFile))
	if err != nil || strings.TrimSpace(inFile) == "" {
		return errors.New("zmb_input_invalid")
	}
	dataDir, err = filepath.Abs(strings.TrimSpace(dataDir))
	if err != nil || strings.TrimSpace(dataDir) == "" {
		return errors.New("restore_directory_invalid")
	}
	raw, err := os.ReadFile(inFile)
	if err != nil {
		return err
	}
	files, err := openZMB(raw, passphrase)
	if err != nil {
		return err
	}
	lock, err := lockDataDir(dataDir)
	if err != nil {
		return err
	}
	defer lock.Close()
	for _, name := range []string{"catalog.db-wal", "catalog.db-shm", "catalog.db-journal"} {
		if _, err := os.Lstat(filepath.Join(dataDir, name)); err == nil {
			return fmt.Errorf("restore_target_sidecar_present: %s", name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	for _, name := range []string{"catalog.db", "master.key"} {
		content, ok := files[name]
		if !ok {
			return fmt.Errorf("%w: missing %s", ErrZMBCorrupt, name)
		}
		temporary := filepath.Join(dataDir, name+".restore-"+catalogRandomSuffix())
		if err := os.WriteFile(temporary, content, 0o600); err != nil {
			_ = os.Remove(temporary)
			return err
		}
		if err := replaceFile(temporary, filepath.Join(dataDir, name)); err != nil {
			_ = os.Remove(temporary)
			return err
		}
	}
	return nil
}

func buildZMBPayload(files map[string][]byte) ([]byte, error) {
	manifest := zmbManifest{CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), Files: map[string]string{}}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	// Deterministic ordering keeps the archive reproducible.
	for i := 1; i < len(names); i++ {
		for j := i; j > 0 && names[j] < names[j-1]; j-- {
			names[j], names[j-1] = names[j-1], names[j]
		}
	}
	var buffer bytes.Buffer
	zipWriter := zip.NewWriter(&buffer)
	for _, name := range names {
		entry, err := zipWriter.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err := entry.Write(files[name]); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(files[name])
		manifest.Files[name] = hex.EncodeToString(sum[:])
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	entry, err := zipWriter.Create("manifest.json")
	if err != nil {
		return nil, err
	}
	if _, err := entry.Write(manifestBytes); err != nil {
		return nil, err
	}
	if err := zipWriter.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func sealZMB(payload []byte, passphrase string) ([]byte, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	key := pbkdf2Key(passphrase, salt, zmbPBKDF2Iterations, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// The GCM tag is 16 bytes; compute the final body length up front so the
	// header can be part of the authenticated associated data.
	ciphertextLength := len(payload) + 16
	headerBytes, err := json.Marshal(zmbHeader{
		Version: 1, Salt: hex.EncodeToString(salt), Nonce: hex.EncodeToString(nonce),
		Iterations: zmbPBKDF2Iterations, CiphertextLength: ciphertextLength,
	})
	if err != nil {
		return nil, err
	}
	ciphertext := gcm.Seal(nil, nonce, payload, headerBytes)
	if len(ciphertext) != ciphertextLength {
		return nil, errors.New("zmb_seal_length_mismatch")
	}
	out := make([]byte, 0, len(zmbMagic)+4+len(headerBytes)+len(ciphertext))
	out = append(out, zmbMagic...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(headerBytes)))
	out = append(out, headerBytes...)
	out = append(out, ciphertext...)
	return out, nil
}

func openZMB(raw []byte, passphrase string) (map[string][]byte, error) {
	if len(raw) < len(zmbMagic)+4 {
		return nil, ErrZMBTruncated
	}
	if string(raw[:len(zmbMagic)]) != zmbMagic {
		return nil, ErrZMBCorrupt
	}
	offset := len(zmbMagic)
	headerLength := binary.BigEndian.Uint32(raw[offset:])
	headerStart := offset + 4
	if headerLength == 0 || int(headerLength) > 1<<20 {
		return nil, ErrZMBCorrupt
	}
	if headerStart+int(headerLength) > len(raw) {
		return nil, ErrZMBTruncated
	}
	var header zmbHeader
	if err := json.Unmarshal(raw[headerStart:headerStart+int(headerLength)], &header); err != nil {
		return nil, ErrZMBCorrupt
	}
	if header.Version != 1 || header.Iterations <= 0 || header.Iterations > 10_000_000 {
		return nil, ErrZMBCorrupt
	}
	if header.CiphertextLength <= 0 {
		return nil, ErrZMBCorrupt
	}
	salt, err := hex.DecodeString(header.Salt)
	if err != nil || len(salt) == 0 {
		return nil, ErrZMBCorrupt
	}
	nonce, err := hex.DecodeString(header.Nonce)
	if err != nil || len(nonce) != 12 {
		return nil, ErrZMBCorrupt
	}
	ciphertext := raw[headerStart+int(headerLength):]
	if len(ciphertext) != header.CiphertextLength {
		return nil, ErrZMBTruncated
	}
	key := pbkdf2Key(passphrase, salt, header.Iterations, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrZMBCorrupt
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrZMBCorrupt
	}
	payload, err := gcm.Open(nil, nonce, ciphertext, raw[headerStart:headerStart+int(headerLength)])
	if err != nil {
		return nil, ErrZMBWrongPassphrase
	}
	zipReader, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return nil, ErrZMBCorrupt
	}
	manifestBytes, err := readZMBZipEntry(zipReader, "manifest.json")
	if err != nil {
		return nil, err
	}
	var manifest zmbManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil || len(manifest.Files) == 0 {
		return nil, ErrZMBCorrupt
	}
	files := map[string][]byte{}
	for name, expectedHash := range manifest.Files {
		content, err := readZMBZipEntry(zipReader, name)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(content)
		if hex.EncodeToString(sum[:]) != expectedHash {
			return nil, ErrZMBCorrupt
		}
		files[name] = content
	}
	return files, nil
}

func readZMBZipEntry(reader *zip.Reader, name string) ([]byte, error) {
	for _, file := range reader.File {
		if file.Name != name {
			continue
		}
		if file.UncompressedSize64 > 64<<20 {
			return nil, ErrZMBCorrupt
		}
		rc, err := file.Open()
		if err != nil {
			return nil, ErrZMBCorrupt
		}
		defer rc.Close()
		content, err := io.ReadAll(io.LimitReader(rc, 64<<20+1))
		if err != nil || len(content) > 64<<20 {
			return nil, ErrZMBCorrupt
		}
		return content, nil
	}
	return nil, fmt.Errorf("%w: missing %s", ErrZMBCorrupt, name)
}

// pbkdf2Key implements PBKDF2-HMAC-SHA256 per RFC 2898 using the standard
// library, avoiding a new external dependency.
func pbkdf2Key(password string, salt []byte, iterations, keyLength int) []byte {
	mac := hmac.New(sha256.New, []byte(password))
	hashLength := mac.Size()
	blocks := (keyLength + hashLength - 1) / hashLength
	out := make([]byte, 0, blocks*hashLength)
	buf := make([]byte, 4)
	for block := 1; block <= blocks; block++ {
		mac.Reset()
		mac.Write(salt)
		binary.BigEndian.PutUint32(buf, uint32(block))
		mac.Write(buf)
		u := mac.Sum(nil)
		t := make([]byte, len(u))
		copy(t, u)
		for iteration := 2; iteration <= iterations; iteration++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(nil)
			for index := range t {
				t[index] ^= u[index]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLength]
}
