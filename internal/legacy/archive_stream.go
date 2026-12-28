package legacy

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"filippo.io/age"
	"github.com/Cnkore007/Linyan/internal/store"
)

const (
	streamFormatVersion         = "1.2"
	plainStreamMagic            = "LINYAN2\x00"
	ageMagic                    = "age-encryption.org/v1\n"
	maxLegacyArchiveBytes       = MaxUnpackedTotalSize + 4*1024*1024
	maxAttachmentTotal    int64 = 32 * 1024 * 1024 * 1024
	maxArchiveEntries           = 10000
	attachmentPrefix            = "attachments/"
)

var attachmentIDPattern = regexp.MustCompile(`^att-[a-z0-9-]{1,82}$`)

func validAttachment(a store.LegacyAttachment) bool {
	return attachmentIDPattern.MatchString(a.ID) && validAttachmentName(a.Name) && a.Bytes >= 0 &&
		a.Bytes <= store.MaxAttachmentBytes && validDigest(a.SHA256)
}

func validDigest(digest string) bool {
	if len(digest) != sha256.Size*2 || strings.ToLower(digest) != digest {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func validAttachmentName(name string) bool {
	return name != "" && name != "." && name != ".." && utf8.ValidString(name) && len(name) <= 255 &&
		!strings.ContainsAny(name, "/\\\x00\r\n")
}

func AddAttachment(ctx context.Context, st *store.Store, sourcePath string) (store.LegacyAttachment, error) {
	if !filepath.IsAbs(sourcePath) || !validAttachmentName(filepath.Base(sourcePath)) {
		return store.LegacyAttachment{}, errors.New("legacy: an absolute regular file path is required")
	}
	file, info, err := openRegularFile(sourcePath)
	if err != nil {
		return store.LegacyAttachment{}, err
	}
	defer file.Close()

	a := store.LegacyAttachment{ID: store.NewID("att"), Name: filepath.Base(sourcePath), Bytes: info.Size()}
	var added store.LegacyAttachment
	err = st.Transaction(ctx, func(tx *store.Store) error {
		var err error
		added, _, err = tx.PutLegacyAttachment(ctx, a, file)
		if err != nil {
			return err
		}
		after, err := file.Stat()
		if err != nil {
			return err
		}
		if after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
			return errors.New("legacy: attachment changed while reading")
		}
		return nil
	})
	if err != nil {
		return store.LegacyAttachment{}, err
	}
	return added, nil
}

func writeStreamArchive(ctx context.Context, st *store.Store, opts ExportOptions, m Manifest, files []archiveFile) (int64, error) {
	dir := filepath.Dir(opts.OutputPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	name := filepath.Base(opts.OutputPath)
	tempName := ".linyan-" + store.NewID("pending")
	if opts.noReplace {
		tempName = "." + name + ".pending"
		if err := root.Remove(tempName); err != nil && !errors.Is(err, os.ErrNotExist) {
			return 0, err
		}
	}
	file, err := root.OpenFile(tempName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return 0, err
	}
	defer root.Remove(tempName)
	defer file.Close()

	var output io.Writer = file
	var encrypted io.WriteCloser
	if opts.Passphrase != "" {
		recipient, err := age.NewScryptRecipient(opts.Passphrase)
		if err != nil {
			return 0, err
		}
		recipient.SetWorkFactor(17)
		encrypted, err = age.Encrypt(file, recipient)
		if err != nil {
			return 0, err
		}
		output = encrypted
	} else if _, err := io.WriteString(file, plainStreamMagic); err != nil {
		return 0, err
	}
	writer := tar.NewWriter(output)
	manifest, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return 0, err
	}
	writeData := func(path string, data []byte) error {
		if err := writer.WriteHeader(&tar.Header{Name: path, Mode: 0o600, Size: int64(len(data))}); err != nil {
			return err
		}
		_, err := writer.Write(data)
		return err
	}
	if err := writeData("manifest.json", manifest); err != nil {
		return 0, err
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if err := writeData(f.path, f.data); err != nil {
			return 0, err
		}
	}
	for _, a := range m.Attachments {
		if err := writer.WriteHeader(&tar.Header{Name: attachmentPrefix + a.ID, Mode: 0o600, Size: a.Bytes}); err != nil {
			return 0, err
		}
		if err := st.WriteLegacyAttachment(ctx, a, writer); err != nil {
			return 0, err
		}
	}
	if err := writer.Close(); err != nil {
		return 0, err
	}
	if encrypted != nil {
		if err := encrypted.Close(); err != nil {
			return 0, err
		}
	}
	if err := file.Sync(); err != nil {
		return 0, err
	}
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	if _, _, err := verifyArchiveFile(ctx, file, info.Size(), opts.Passphrase, nil); err != nil {
		return 0, fmt.Errorf("legacy: post-write verify failed: %w", err)
	}
	if err := file.Close(); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if opts.noReplace {
		if err := publishWithoutReplacement(root, tempName, name); err != nil {
			return 0, err
		}
	} else if err := root.Rename(tempName, name); err != nil {
		return 0, err
	}
	return info.Size(), nil
}

type attachmentReceiver func(Manifest, store.LegacyAttachment, io.Reader) error

func readAndVerifyArchive(ctx context.Context, archivePath, passphrase string, receive attachmentReceiver) (Manifest, map[string][]byte, error) {
	file, info, err := openRegularFile(archivePath)
	if err != nil {
		return Manifest{}, nil, err
	}
	defer file.Close()
	return verifyArchiveFile(ctx, file, info.Size(), passphrase, receive)
}

func verifyArchiveFile(ctx context.Context, file *os.File, size int64, passphrase string, receive attachmentReceiver) (Manifest, map[string][]byte, error) {
	input := bufio.NewReader(file)
	header, _ := input.Peek(len(ageMagic))
	switch {
	case bytes.HasPrefix(header, []byte(ageMagic)):
		if passphrase == "" {
			return Manifest{}, nil, ErrWrongPassphrase
		}
		identity, err := age.NewScryptIdentity(passphrase)
		if err != nil {
			return Manifest{}, nil, err
		}
		identity.SetMaxWorkFactor(18)
		payload, err := age.Decrypt(input, identity)
		if err != nil {
			return Manifest{}, nil, fmt.Errorf("%w: %v", ErrWrongPassphrase, err)
		}
		return verifyStream(ctx, payload, true, receive)
	case bytes.HasPrefix(header, []byte(plainStreamMagic)):
		input.Discard(len(plainStreamMagic))
		return verifyStream(ctx, input, false, receive)
	default:
		if size > maxLegacyArchiveBytes {
			return Manifest{}, nil, errors.New("legacy: old archive exceeds file size budget")
		}
		var source io.ReaderAt = file
		wrapped := bytes.HasPrefix(header, encMagic)
		if wrapped {
			raw, err := io.ReadAll(io.LimitReader(input, maxLegacyArchiveBytes+1))
			if err != nil {
				return Manifest{}, nil, err
			}
			if len(raw) > maxLegacyArchiveBytes {
				return Manifest{}, nil, ErrBadArchive
			}
			payload, err := decryptPayload(raw, passphrase)
			if err != nil {
				return Manifest{}, nil, err
			}
			source = bytes.NewReader(payload)
			size = int64(len(payload))
		}
		manifest, files, err := verifyLegacyZIP(ctx, source, size)
		manifest.Encrypted = wrapped
		return manifest, files, err
	}
}

type contextReader struct {
	ctx   context.Context
	input io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.input.Read(p)
}

type archiveReadCounter struct {
	io.Reader
	read int64
}

func (r *archiveReadCounter) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.read += int64(n)
	return n, err
}

func verifyStream(ctx context.Context, payload io.Reader, encrypted bool, receive attachmentReceiver) (Manifest, map[string][]byte, error) {
	payload = io.LimitReader(payload, maxAttachmentTotal+MaxUnpackedTotalSize+64*1024*1024+1)
	input := &archiveReadCounter{Reader: contextReader{ctx, payload}}
	reader := tar.NewReader(input)
	header, err := reader.Next()
	if err != nil || header.Name != "manifest.json" || header.Typeflag != tar.TypeReg || header.Size < 0 || header.Size > 4*1024*1024 {
		return Manifest{}, nil, fmt.Errorf("%w: missing or invalid manifest", ErrBadArchive)
	}
	manifestBytes, err := io.ReadAll(reader)
	if err != nil {
		return Manifest{}, nil, err
	}
	var m Manifest
	if err := json.Unmarshal(manifestBytes, &m); err != nil {
		return Manifest{}, nil, fmt.Errorf("%w: invalid manifest", ErrBadArchive)
	}
	if m.Format != FormatName || m.SnapshotID == "" || m.Encrypted != encrypted {
		return Manifest{}, nil, ErrBadArchive
	}
	if m.FormatVersion != streamFormatVersion && m.FormatVersion != "1.1" {
		return Manifest{}, nil, ErrUnsupportedVersion
	}
	entries, attachments, err := streamManifestEntries(m)
	if err != nil {
		return Manifest{}, nil, err
	}
	files := make(map[string][]byte)
	lastSize := header.Size
	for {
		before := input.read
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			padding := (512 - lastSize%512) % 512
			if input.read-before != padding+1024 {
				return Manifest{}, nil, fmt.Errorf("%w: incomplete archive trailer", ErrBadArchive)
			}
			break
		}
		if err != nil {
			return Manifest{}, nil, err
		}
		if !isSafeArchivePath(header.Name) || header.Typeflag != tar.TypeReg {
			return Manifest{}, nil, ErrUnsafePath
		}
		entry, exists := entries[header.Name]
		if !exists || header.Size != entry.Bytes {
			return Manifest{}, nil, fmt.Errorf("%w: unexpected entry or size for %s", ErrIntegrityMismatch, header.Name)
		}
		delete(entries, header.Name)
		lastSize = header.Size
		hash := sha256.New()
		data := io.TeeReader(reader, hash)
		if a, ok := attachments[header.Name]; ok {
			if receive != nil {
				if err := receive(m, a, data); err != nil {
					return Manifest{}, nil, err
				}
			}
			if _, err := io.Copy(io.Discard, data); err != nil {
				return Manifest{}, nil, err
			}
		} else {
			b, err := io.ReadAll(data)
			if err != nil {
				return Manifest{}, nil, err
			}
			files[header.Name] = b
		}
		if hex.EncodeToString(hash.Sum(nil)) != entry.SHA256 {
			return Manifest{}, nil, fmt.Errorf("%w: %s", ErrIntegrityMismatch, header.Name)
		}
	}
	if len(entries) != 0 {
		return Manifest{}, nil, fmt.Errorf("%w: missing entries", ErrIntegrityMismatch)
	}
	// Read through the age reader after TAR EOF to authenticate the final chunk
	// and reject trailing data. A standard TAR writer emits no further records.
	if n, err := io.Copy(io.Discard, io.LimitReader(input, 1)); n != 0 || err != nil {
		return Manifest{}, nil, fmt.Errorf("%w: invalid archive trailer", ErrBadArchive)
	}
	return m, files, nil
}

func streamManifestEntries(m Manifest) (map[string]ManifestFile, map[string]store.LegacyAttachment, error) {
	if len(m.Files) > maxArchiveEntries || len(m.Attachments) > len(m.Files) {
		return nil, nil, ErrBadArchive
	}
	entries := make(map[string]ManifestFile, len(m.Files))
	attachments := make(map[string]store.LegacyAttachment, len(m.Attachments))
	var attachmentBytes, metadataBytes int64
	for _, a := range m.Attachments {
		name := attachmentPrefix + a.ID
		if _, exists := attachments[name]; exists || !validAttachment(a) || a.Bytes > maxAttachmentTotal-attachmentBytes {
			return nil, nil, ErrBadArchive
		}
		attachmentBytes += a.Bytes
		attachments[name] = a
	}
	for _, f := range m.Files {
		if _, exists := entries[f.Path]; exists || f.Path == "manifest.json" || !isSafeArchivePath(f.Path) {
			return nil, nil, ErrUnsafePath
		}
		if !validDigest(f.SHA256) || f.Bytes < 0 {
			return nil, nil, ErrIntegrityMismatch
		}
		if strings.HasPrefix(f.Path, attachmentPrefix) {
			a, exists := attachments[f.Path]
			if !exists || a.Bytes != f.Bytes || a.SHA256 != f.SHA256 {
				return nil, nil, ErrIntegrityMismatch
			}
		} else {
			if f.Bytes > MaxUnpackedTotalSize-metadataBytes {
				return nil, nil, errors.New("legacy: archive metadata exceeds size budget")
			}
			metadataBytes += f.Bytes
		}
		entries[f.Path] = f
	}
	for name := range attachments {
		if _, ok := entries[name]; !ok {
			return nil, nil, ErrIntegrityMismatch
		}
	}
	return entries, attachments, nil
}

func verifyLegacyZIP(ctx context.Context, input io.ReaderAt, size int64) (Manifest, map[string][]byte, error) {
	zr, err := zip.NewReader(input, size)
	if err != nil {
		return Manifest{}, nil, fmt.Errorf("%w: invalid zip: %v", ErrBadArchive, err)
	}
	if len(zr.File) > maxArchiveEntries {
		return Manifest{}, nil, ErrBadArchive
	}
	return verifyLegacyEntries(ctx, zr)
}

// SaveAttachment writes a verified copy to the directory chosen by the user.
func SaveAttachment(ctx context.Context, st *store.Store, id, directory string) (string, error) {
	if !attachmentIDPattern.MatchString(id) || !filepath.IsAbs(directory) {
		return "", errors.New("legacy: attachment ID and absolute destination directory are required")
	}
	a, err := st.GetLegacyAttachment(ctx, id)
	if err != nil {
		return "", err
	}
	if !validAttachment(a) {
		return "", ErrBadArchive
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return "", err
	}
	defer root.Close()
	name := a.Name
	if !filepath.IsLocal(name) || strings.ContainsAny(name, `<>:"|?*`) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		name = a.ID
	}
	temp := ".linyan-" + store.NewID("attachment")
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer root.Remove(temp)
	defer file.Close()
	if err := st.WriteLegacyAttachment(ctx, a, file); err != nil {
		return "", err
	}
	if err := file.Sync(); err != nil {
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := publishWithoutReplacement(root, temp, name); err != nil {
		return "", err
	}
	return filepath.Join(directory, name), nil
}
