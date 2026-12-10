package bits

import (
	"errors"
	"testing"
)

func TestNewHandleSpec(t *testing.T) {
	tests := []struct {
		name         string
		lengthBits   uint8
		wantBits     uint8
		wantBitSpace uint8
		wantMaxLen   uint64
		wantMaxID    uint64
		wantErr      bool
	}{
		{
			name:         "zero defaults to 32 bits",
			lengthBits:   0,
			wantBits:     32,
			wantBitSpace: 16,
			wantMaxLen:   (uint64(1) << 32) - 1,
			wantMaxID:    (uint64(1) << 16) - 1,
		},
		{
			name:         "1 bit length leaves 47 bits for ID",
			lengthBits:   1,
			wantBits:     1,
			wantBitSpace: 47,
			wantMaxLen:   1,
			wantMaxID:    (uint64(1) << 47) - 1,
		},
		{
			name:         "16 bit length leaves 32 bits for ID",
			lengthBits:   16,
			wantBits:     16,
			wantBitSpace: 32,
			wantMaxLen:   (uint64(1) << 16) - 1,
			wantMaxID:    (uint64(1) << 32) - 1,
		},
		{
			name:         "32 bit length leaves 16 bits for ID",
			lengthBits:   32,
			wantBits:     32,
			wantBitSpace: 16,
			wantMaxLen:   (uint64(1) << 32) - 1,
			wantMaxID:    (uint64(1) << 16) - 1,
		},
		{
			name:       "33 bits exceeds max allowed 32",
			lengthBits: 33,
			wantErr:    true,
		},
		{
			name:       "255 bits exceeds max allowed 32",
			lengthBits: 255,
			wantErr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := NewHandleSpec(tc.lengthBits)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for lengthBits=%d, got nil", tc.lengthBits)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := spec.ConfiguredLengthBits(); got != tc.wantBits {
				t.Errorf("ConfiguredLengthBits() = %d, want %d", got, tc.wantBits)
			}
			if got := spec.BitSpace(); got != tc.wantBitSpace {
				t.Errorf("BitSpace() = %d, want %d", got, tc.wantBitSpace)
			}
			if got := spec.MaxLength(); got != tc.wantMaxLen {
				t.Errorf("MaxLength() = %d, want %d", got, tc.wantMaxLen)
			}
			if got := spec.MaxID(); got != tc.wantMaxID {
				t.Errorf("MaxID() = %d, want %d", got, tc.wantMaxID)
			}
		})
	}
}

func TestHandleSpec_HandleValidationAndPacking(t *testing.T) {
	spec, err := NewHandleSpec(20)
	if err != nil {
		t.Fatalf("NewHandleSpec failed: %v", err)
	}

	// Valid boundary values: max offset (MaxOffset-1 = 65535), length = MaxLength ((1<<20)-1)
	maxOffset := MaxOffset - 1
	maxLen := int(spec.MaxLength())
	h, err := spec.Handle(maxOffset, maxLen)
	if err != nil {
		t.Fatalf("expected valid handle at max bounds, got error: %v", err)
	}
	if got := h.Offset(); got != uint32(maxOffset) {
		t.Errorf("Offset() = %d, want %d", got, maxOffset)
	}
	if got := spec.Length(h); got != uint32(maxLen) {
		t.Errorf("Length() = %d, want %d", got, maxLen)
	}
	if got := spec.ID(h); got != 0 {
		t.Errorf("ID() = %d, want 0", got)
	}

	// Invalid cases
	invalidCases := []struct {
		name    string
		offset  int
		length  int
		wantErr error
	}{
		{
			name:    "negative offset",
			offset:  -1,
			length:  10,
			wantErr: ErrOffsetOutOfBounds,
		},
		{
			name:    "offset at MaxOffset (65536 rejected)",
			offset:  MaxOffset,
			length:  10,
			wantErr: ErrOffsetOutOfBounds,
		},
		{
			name:    "negative length",
			offset:  0,
			length:  -1,
			wantErr: ErrLengthNegative,
		},
		{
			name:    "length above MaxLength",
			offset:  0,
			length:  maxLen + 1,
			wantErr: ErrLengthExceedsBitSpace,
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			gotH, err := spec.Handle(tc.offset, tc.length)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got error %v, want %v", err, tc.wantErr)
			}
			if gotH != 0 {
				t.Errorf("expected zero Handle on error, got %#x", gotH)
			}
		})
	}
}

func TestHandleSpec_HighBit32LengthUnsigned(t *testing.T) {
	spec, err := NewHandleSpec(32)
	if err != nil {
		t.Fatalf("NewHandleSpec(32) failed: %v", err)
	}

	// 1 << 31 sets bit 31; must stay positive as uint32
	const highLen = 1 << 31
	h, err := spec.Handle(123, highLen)
	if err != nil {
		t.Fatalf("Handle failed: %v", err)
	}

	gotLen := spec.Length(h)
	if gotLen != highLen {
		t.Errorf("Length(h) = %d, want %d", gotLen, highLen)
	}
	if gotLen <= 0 {
		t.Errorf("expected positive length, got %d", gotLen)
	}
}

func TestHandleSpec_Shift(t *testing.T) {
	spec, err := NewHandleSpec(16)
	if err != nil {
		t.Fatalf("NewHandleSpec failed: %v", err)
	}

	base, err := spec.Handle(100, 500)
	if err != nil {
		t.Fatalf("Handle failed: %v", err)
	}
	base, err = spec.SetID(base, 42)
	if err != nil {
		t.Fatalf("SetID failed: %v", err)
	}

	// Positive shift preserves length and ID
	shiftedUp, err := spec.Shift(base, 250)
	if err != nil {
		t.Fatalf("Shift(+250) failed: %v", err)
	}
	if shiftedUp.Offset() != 350 {
		t.Errorf("Offset() = %d, want 350", shiftedUp.Offset())
	}
	if spec.Length(shiftedUp) != 500 {
		t.Errorf("Length() = %d, want 500", spec.Length(shiftedUp))
	}
	if spec.ID(shiftedUp) != 42 {
		t.Errorf("ID() = %d, want 42", spec.ID(shiftedUp))
	}

	// Negative shift back to 0
	shiftedDown, err := spec.Shift(shiftedUp, -350)
	if err != nil {
		t.Fatalf("Shift(-350) failed: %v", err)
	}
	if shiftedDown.Offset() != 0 {
		t.Errorf("Offset() = %d, want 0", shiftedDown.Offset())
	}

	// Shift below 0 returns original handle and error
	underflow, err := spec.Shift(shiftedDown, -1)
	if !errors.Is(err, ErrOffsetOutOfBounds) {
		t.Errorf("got error %v, want %v", err, ErrOffsetOutOfBounds)
	}
	if underflow != shiftedDown {
		t.Errorf("expected original handle %#x on error, got %#x", shiftedDown, underflow)
	}

	// Shift above MaxOffset returns original handle and error
	overflow, err := spec.Shift(base, MaxOffset-100+1)
	if !errors.Is(err, ErrOffsetOutOfBounds) {
		t.Errorf("got error %v, want %v", err, ErrOffsetOutOfBounds)
	}
	if overflow != base {
		t.Errorf("expected original handle %#x on error, got %#x", base, overflow)
	}
}

func TestHandleSpec_SetIDAndID(t *testing.T) {
	spec, err := NewHandleSpec(12) // 12 bits length -> 36 bits ID space
	if err != nil {
		t.Fatalf("NewHandleSpec failed: %v", err)
	}

	h, err := spec.Handle(1024, 256)
	if err != nil {
		t.Fatalf("Handle failed: %v", err)
	}

	maxID := spec.MaxID()
	hWithMaxID, err := spec.SetID(h, maxID)
	if err != nil {
		t.Fatalf("SetID(maxID) failed: %v", err)
	}
	if got := spec.ID(hWithMaxID); got != maxID {
		t.Errorf("ID() = %d, want %d", got, maxID)
	}
	if got := hWithMaxID.Offset(); got != 1024 {
		t.Errorf("Offset() = %d, want 1024", got)
	}
	if got := spec.Length(hWithMaxID); got != 256 {
		t.Errorf("Length() = %d, want 256", got)
	}

	// Overwriting ID replaces previous ID cleanly without touching offset/length
	hReplaced, err := spec.SetID(hWithMaxID, 99)
	if err != nil {
		t.Fatalf("SetID(99) failed: %v", err)
	}
	if got := spec.ID(hReplaced); got != 99 {
		t.Errorf("ID() = %d, want 99", got)
	}
	if got := hReplaced.Offset(); got != 1024 {
		t.Errorf("Offset() = %d, want 1024", got)
	}
	if got := spec.Length(hReplaced); got != 256 {
		t.Errorf("Length() = %d, want 256", got)
	}

	// ID exceeding MaxID returns original handle and error
	tooLargeID := maxID + 1
	gotErrHandle, err := spec.SetID(hReplaced, tooLargeID)
	if !errors.Is(err, ErrIDExceedsBitSpace) {
		t.Errorf("got error %v, want %v", err, ErrIDExceedsBitSpace)
	}
	if gotErrHandle != hReplaced {
		t.Errorf("expected original handle %#x on error, got %#x", hReplaced, gotErrHandle)
	}
}
