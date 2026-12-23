package credential

import (
	"context"
	"unsafe"
)

// PutJournaled reserves the cleanup-only reference before dispatch. Unlike
// Put, this allows a caller to recover even if the process exits in CredWrite.
func (s *Store) PutJournaled(ctx context.Context, id, binding, secret string, prepare func(string) error) (string, error) {
	ref := newReference()
	target, err := targetName(id, binding, ref)
	if err != nil || len(secret) > maxCredentialBlob {
		return "", ErrInvalid
	}
	if s.write.Find() != nil {
		return "", ErrUnavailable
	}
	if err = prepare(pendingPrefix + ref); err != nil {
		return "", err
	}
	// Prepare synchronously: invoke may return before the native call ends.
	return invoke(ctx, pendingPrefix+ref, func() (string, error) {
		buf := []byte(secret)
		defer clear(buf)
		item := credentialW{kind: credTypeGeneric, targetName: target, persist: credPersistLocalMachine, blobSize: uint32(len(buf)), blob: unsafe.SliceData(buf)}
		ok, _, err := s.write.Call(uintptr(unsafe.Pointer(&item)), 0)
		if ok == 0 {
			return "", storeError(err)
		}
		return ref, nil
	})
}
