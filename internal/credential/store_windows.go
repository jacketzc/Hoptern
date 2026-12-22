package credential

import (
	"context"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	credTypeGeneric         = 1
	credPersistLocalMachine = 2       // Persist for this user only, without roaming.
	maxCredentialBlob       = 5 * 512 // CRED_MAX_CREDENTIAL_BLOB_SIZE
)

// CREDENTIALW from wincred.h. Generic credentials contain opaque bytes.
type credentialW struct {
	flags, kind             uint32
	targetName, comment     *uint16
	lastWritten             windows.Filetime
	blobSize                uint32
	blob                    *byte
	persist, attributeCount uint32
	attributes              unsafe.Pointer
	targetAlias, userName   *uint16
}

type Store struct {
	read, write, delete, free *windows.LazyProc
}

var (
	advapi = windows.NewLazySystemDLL("advapi32.dll")
	native = Store{
		read:   advapi.NewProc("CredReadW"),
		write:  advapi.NewProc("CredWriteW"),
		delete: advapi.NewProc("CredDeleteW"),
		free:   advapi.NewProc("CredFree"),
	}
)

func New() *Store {
	s := native
	return &s
}

// WinCred looks up names case-insensitively. References are always generated
// in lowercase. Reject noncanonical aliases, including cleanup-only references.
func targetName(id, binding, ref string) (*uint16, error) {
	profile, err := profileHash(id, binding, ref)
	if err != nil || strings.ToLower(ref) != ref {
		return nil, ErrInvalid
	}
	return windows.UTF16PtrFromString("Hoptern/SSH/" + profile + "/" + strings.ToLower(binding) + "/" + ref)
}

func storeError(err error) error {
	switch err {
	case windows.ERROR_NOT_FOUND:
		return ErrNotFound
	case windows.ERROR_ACCESS_DENIED:
		return ErrLocked
	default:
		return ErrUnavailable
	}
}

// Credential Manager calls are synchronous and cannot be interrupted.
// Limit outstanding calls even across different Store instances. Only a
// dispatched write can require cleanup if the caller stops waiting.
var slots = make(chan struct{}, 4)

func invoke(ctx context.Context, pending string, call func() (string, error)) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		<-slots
		return "", err
	}
	type result struct {
		value string
		err   error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-slots }()
		value, err := call()
		done <- result{value, err}
	}()
	select {
	case r := <-done:
		if ctx.Err() != nil && r.err == nil {
			return pending, ctx.Err()
		}
		return r.value, r.err
	case <-ctx.Done():
		return pending, ctx.Err()
	}
}

func (s *Store) Put(ctx context.Context, id, binding, secret string) (string, error) {
	ref := newReference()
	target, err := targetName(id, binding, ref)
	if err != nil || len(secret) > maxCredentialBlob {
		return "", ErrInvalid
	}
	return invoke(ctx, pendingPrefix+ref, func() (string, error) {
		if s.write.Find() != nil {
			return "", ErrUnavailable
		}
		buf := []byte(secret)
		defer clear(buf)
		item := credentialW{
			kind: credTypeGeneric, targetName: target, persist: credPersistLocalMachine,
			blobSize: uint32(len(buf)), blob: unsafe.SliceData(buf),
		}
		ok, _, err := s.write.Call(uintptr(unsafe.Pointer(&item)), 0)
		if ok == 0 {
			return "", storeError(err)
		}
		return ref, nil
	})
}

func (s *Store) Get(ctx context.Context, id, binding, ref string) (string, error) {
	target, err := targetName(id, binding, ref)
	if err != nil {
		return "", err
	}
	return invoke(ctx, "", func() (string, error) {
		if s.read.Find() != nil || s.free.Find() != nil {
			return "", ErrUnavailable
		}
		var item *credentialW
		ok, _, err := s.read.Call(uintptr(unsafe.Pointer(target)), credTypeGeneric, 0, uintptr(unsafe.Pointer(&item)))
		if ok == 0 {
			return "", storeError(err)
		}
		defer s.free.Call(uintptr(unsafe.Pointer(item)))
		if item.kind != credTypeGeneric || windows.UTF16PtrToString(item.targetName) != windows.UTF16PtrToString(target) ||
			item.blobSize > maxCredentialBlob || (item.blobSize != 0 && item.blob == nil) {
			return "", ErrMismatch
		}
		buf := unsafe.Slice(item.blob, item.blobSize)
		defer clear(buf)
		return string(buf), nil
	})
}

func (s *Store) Delete(ctx context.Context, id, binding, ref string) error {
	ref, pending := strings.CutPrefix(ref, pendingPrefix)
	target, err := targetName(id, binding, ref)
	if err != nil {
		return err
	}
	_, err = invoke(ctx, "", func() (string, error) {
		if s.delete.Find() != nil {
			return "", ErrUnavailable
		}
		ok, _, err := s.delete.Call(uintptr(unsafe.Pointer(target)), credTypeGeneric, 0)
		if ok == 0 {
			return "", storeError(err)
		}
		return "", nil
	})
	if err == ErrNotFound {
		if pending {
			return ErrCleanupPending
		}
		return nil
	}
	return err
}
