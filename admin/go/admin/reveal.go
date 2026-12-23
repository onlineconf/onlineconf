package admin

import (
	"context"
	"fmt"
)

// Reveals: the only way plaintext of an encrypted value leaves the server.
// A reveal is checked against the right the read computed for the row
// (CanReveal: the reveal policy applied to the caller's access), recorded
// in the audit log before any decryption happens (and thereby announced to
// the parameter's owners), and then decrypted. The right is not derived a
// second time from RW, which a freeze lowers while it leaves reveals alone.

// RevealParameter replaces the parameter's masked value with its plaintext
// for the caller: reveal right, audit row, decryption. A plaintext parameter
// is left alone (no event).
func RevealParameter(ctx context.Context, p *Parameter) error {
	if !p.Encrypted {
		return nil
	}
	if !p.CanReveal {
		return ErrRevealDenied
	}
	if err := recordAudit(ctx, p.ID, p.Path, AuditRevealView); err != nil {
		return err
	}
	plaintext, err := decryptStored(p.Encrypted, p.storedValue)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	p.Value = plaintext
	return nil
}

// RevealLog decrypts the encrypted versions of a history page whose node the
// caller may reveal, recording one audit row per distinct node revealed.
// Versions the policy does not admit stay masked, without error.
func RevealLog(ctx context.Context, entries []LogEntry, path string) error {
	recorded := map[int]bool{}
	for i := range entries {
		l := &entries[i]
		if !l.Encrypted || !l.CanReveal {
			continue
		}
		if !recorded[l.NodeID] {
			if err := recordAudit(ctx, l.NodeID, path, AuditRevealHistory); err != nil {
				return err
			}
			recorded[l.NodeID] = true
		}
		plaintext, err := decryptStored(l.Encrypted, l.storedValue)
		if err != nil {
			return fmt.Errorf("%w: version %d: %v", ErrDecryptionFailed, l.Version, err)
		}
		l.Value = plaintext
	}
	return nil
}
