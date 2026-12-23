package download

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func hasAll(int) bool { return true }

func TestTakePrefersFreePieces(t *testing.T) {
	pieces := newPieces(newTorrent(t).Info, make([]bool, 5))
	var taken []int
	for range 5 {
		piece, ok := pieces.take(hasAll)
		if !ok {
			t.Fatal("take() = false, want a free piece")
		}
		taken = append(taken, piece.Index)
	}
	slices.Sort(taken)
	if want := []int{0, 1, 2, 3, 4}; !slices.Equal(taken, want) {
		t.Errorf("take() returned the pieces %v, want %v", taken, want)
	}
	if piece, ok := pieces.take(hasAll); ok {
		t.Errorf("take() = %v while all pieces have a peer, want none", piece)
	}

	pieces.release(3)
	if piece, ok := pieces.take(hasAll); !ok || piece.Index != 3 {
		t.Errorf("take() = %v, %t after release(3), want piece 3", piece, ok)
	}
}

func TestTakeReturnsOnlyPiecesOfThePeer(t *testing.T) {
	pieces := newPieces(newTorrent(t).Info, []bool{true, false, false, false, false})
	hasFirstTwo := func(index int) bool { return index < 2 }
	if piece, ok := pieces.take(hasFirstTwo); !ok || piece.Index != 1 {
		t.Errorf("take() = %v, %t, want piece 1", piece, ok)
	}
	if !pieces.needs(hasFirstTwo) {
		t.Error("needs() = false while piece 1 is missing, want true")
	}
	pieces.finish(1)
	if pieces.needs(hasFirstTwo) {
		t.Error("needs() = true after finish(1), want false")
	}
}

func TestTakeRepeatsSlowPieces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pieces := newPieces(newTorrent(t).Info, []bool{true, true, true, true, false})
		// Each step needs a peer more than the one before, but not two.
		for step := range 3 {
			if piece, ok := pieces.take(hasAll); !ok || piece.Index != 4 {
				t.Errorf("take() = %v, %t in step %d, want piece 4", piece, ok, step)
			}
			if piece, ok := pieces.take(hasAll); ok {
				t.Errorf("take() = %v again in step %d, want none", piece, step)
			}
			time.Sleep(pieces.patience)
		}
	})
}

func TestFinishCountsEachPieceOnce(t *testing.T) {
	info := newTorrent(t).Info
	pieces := newPieces(info, []bool{true, true, true, false, false})
	if left := pieces.finish(4); left != pieceLength {
		t.Errorf("finish(4) = %d, want %d", left, pieceLength)
	}
	if left := pieces.finish(4); left != pieceLength {
		t.Errorf("finish(4) = %d the second time, want %d", left, pieceLength)
	}
	if left := pieces.finish(3); left != 0 {
		t.Errorf("finish(3) = %d, want 0", left)
	}
}
