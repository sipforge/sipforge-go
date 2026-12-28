package frame_test

import (
	"bytes"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go/internal/frame"
	"github.com/sipforge/sipforge-go/internal/lifetime"
	"github.com/sipforge/sipforge-go/sip"
)

func TestSharedStorageAccountsForEveryHoldAndOneBacking(t *testing.T) {
	payload := []byte{0x41, 0x00, 0x00}
	firstWire := frameWire("first", payload)
	secondWire := frameWire("second", nil)
	backing := make([]byte, len(firstWire)+len(secondWire), len(firstWire)+len(secondWire)+16)
	copy(backing, firstWire)
	copy(backing[len(firstWire):], secondWire)
	firstWindow, secondWindow := backing[:len(firstWire)], backing[len(firstWire):]
	q := frame.NewQuota(3, cap(backing), nil)
	storage := q.NewStorage(cap(backing))
	firstMessage, secondMessage := parseFrame(t, firstWindow), parseFrame(t, secondWindow)
	first := storage.Borrow(firstMessage, firstWindow)
	second := storage.Borrow(secondMessage, secondWindow)
	checkUsage(t, q, 0, 0)
	if storage.Capacity() != cap(backing) || storage.Pinned() {
		t.Fatalf("new storage capacity = %d, pinned = %t", storage.Capacity(), storage.Pinned())
	}

	firstRef := retainFrame(t, first)
	firstSibling := retainFrame(t, first)
	secondRef := retainFrame(t, second)
	checkUsage(t, q, cap(backing), 3)
	if !storage.Pinned() {
		t.Fatal("storage with live holds is unpinned")
	}
	if first.EndBorrow() || second.EndBorrow() {
		t.Fatal("ending either borrow made a retained frame eligible for reuse")
	}
	if ref, err := first.Retain(); ref != nil || err == nil || errors.Is(err, frame.ErrCapacity) {
		t.Fatalf("retain after end of borrow returned (%v, %v), want a borrow error", ref, err)
	}
	checkUsage(t, q, cap(backing), 3)
	checkFrame(t, firstRef, firstMessage, firstWindow)
	checkFrame(t, secondRef, secondMessage, secondWindow)

	firstRef.Release()
	if firstRef.Message() != nil || firstRef.FrameBytes() != nil {
		t.Fatal("released reference can still read its frame")
	}
	checkFrame(t, firstSibling, firstMessage, firstWindow)
	checkUsage(t, q, cap(backing), 2)
	firstSibling.Release()
	checkUsage(t, q, cap(backing), 1)
	if !storage.Pinned() {
		t.Fatal("releasing all references to the first window unpinned the second")
	}
	checkFrame(t, secondRef, secondMessage, secondWindow)
	secondRef.Release()
	checkUsage(t, q, 0, 0)
	if storage.Pinned() {
		t.Fatal("storage stayed pinned after the final release")
	}
}

func TestRetentionRejectsQuotaWithoutInvalidatingBorrow(t *testing.T) {
	for _, tc := range []struct {
		name     string
		maxHolds int
		maxBytes int
	}{
		{name: "hold limit", maxHolds: 1, maxBytes: 1024},
		{name: "byte limit", maxHolds: 2, maxBytes: 512},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const capacity = 512
			registry := lifetime.NewDiagnostics(2, 0)
			q := frame.NewQuota(tc.maxHolds, tc.maxBytes, registry)
			firstStorage, secondStorage := q.NewStorage(capacity), q.NewStorage(capacity)
			firstWire, secondWire := frameWire("first", nil), frameWire("second", nil)
			firstMessage, secondMessage := parseFrame(t, firstWire), parseFrame(t, secondWire)
			first := firstStorage.Borrow(firstMessage, firstWire)
			second := secondStorage.Borrow(secondMessage, secondWire)
			firstRef := retainFrame(t, first)

			if ref, err := second.Retain(); ref != nil || !errors.Is(err, frame.ErrCapacity) {
				t.Fatalf("retain over limit returned (%v, %v)", ref, err)
			}
			checkUsage(t, q, capacity, 1)
			report := registry.Snapshot()
			if secondStorage.Pinned() || len(report.References) != 1 || report.Omitted != 0 {
				t.Fatalf("rejection left a pin or diagnostic record: %+v", report)
			}
			firstRef.Release()
			secondRef := retainFrame(t, second)
			checkFrame(t, secondRef, secondMessage, secondWire)
			checkUsage(t, q, capacity, 1)
			secondRef.Release()
			checkUsage(t, q, 0, 0)
			if !first.EndBorrow() || !second.EndBorrow() {
				t.Fatal("frame stayed pinned after all holds were released")
			}
		})
	}
}

func TestTrackedFrameGenerationAndConcurrentDuplicateRelease(t *testing.T) {
	const capacity = 512
	registry := lifetime.NewDiagnostics(2, 0)
	q := frame.NewQuota(3, capacity*2, registry)
	firstStorage := q.NewStorage(capacity)
	secondStorage := q.NewStorage(capacity)
	wire := frameWire("diagnostics", nil)
	msg := parseFrame(t, wire)
	first := firstStorage.Borrow(msg, wire)
	sibling := firstStorage.Borrow(msg, wire)
	secondWire := frameWire("omitted", nil)
	second := secondStorage.Borrow(parseFrame(t, secondWire), secondWire)
	firstRef, siblingRef := retainFrame(t, first), retainFrame(t, sibling)
	secondRef := retainFrame(t, second)

	report := registry.Snapshot()
	if len(report.References) != 2 || report.Omitted != 1 {
		t.Fatalf("report = %+v, want two tracked records and one omitted", report)
	}
	a, b := report.References[0], report.References[1]
	if a.Generation == 0 || a.Generation != b.Generation || a.ID == b.ID || a.ID == 0 || b.ID == 0 {
		t.Fatalf("shared frame records = %+v and %+v, want one generation and separate IDs", a, b)
	}
	for _, entry := range report.References {
		if entry.Kind != "frame" || entry.Owner != "frame hold" {
			t.Fatalf("unexpected frame record: %+v", entry)
		}
	}

	start := make(chan struct{})
	panics := make(chan bool, 2)
	for range 2 {
		go func() {
			<-start
			defer func() { panics <- recover() != nil }()
			secondRef.Release()
		}()
	}
	close(start)
	panicCount := 0
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for range 2 {
		select {
		case panicked := <-panics:
			if panicked {
				panicCount++
			}
		case <-timeout.C:
			t.Fatal("timed out waiting for concurrent releases")
		}
	}
	if panicCount != 1 {
		t.Fatalf("concurrent double release produced %d panics, want 1", panicCount)
	}
	checkUsage(t, q, capacity, 2)
	report = registry.Snapshot()
	if len(report.References) != 2 || report.Omitted != 0 {
		t.Fatalf("omitted acquisition did not clear exactly once: %+v", report)
	}
	checkFrame(t, firstRef, msg, wire)
	checkFrame(t, siblingRef, msg, wire)
	firstRef.Release()
	siblingRef.Release()
	checkUsage(t, q, 0, 0)
	report = registry.Snapshot()
	if len(report.References) != 0 || report.Omitted != 0 {
		t.Fatalf("released frames left diagnostic records: %+v", report)
	}
}

func frameWire(id string, body []byte) []byte {
	const prefix = "OPTIONS sip:server.example.test SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP 192.0.2.1:5060;branch=z9hG4bK-frames\r\n" +
		"From: <sip:client@example.test>;tag=client\r\n" +
		"To: <sip:server@example.test>\r\n" +
		"CSeq: 1 OPTIONS\r\n" +
		"Call-ID: "
	wire := []byte(prefix + id + "@example.test\r\n")
	wire = append(wire, "Content-Length: "...)
	wire = strconv.AppendInt(wire, int64(len(body)), 10)
	wire = append(wire, "\r\n\r\n"...)
	return append(wire, body...)
}

func parseFrame(t *testing.T, wire []byte) *sip.Message {
	t.Helper()
	msg, err := sip.Parse(wire)
	if err != nil {
		t.Fatalf("parse test frame: %v", err)
	}
	return msg
}

func retainFrame(t *testing.T, borrow *frame.Backing) *frame.Ref {
	t.Helper()
	ref, err := borrow.Retain()
	if err != nil || ref == nil {
		t.Fatalf("retain frame returned (%v, %v)", ref, err)
	}
	return ref
}

func checkUsage(t *testing.T, q *frame.Quota, wantBytes, wantHolds int) {
	t.Helper()
	charged, holds := q.Usage()
	if charged != wantBytes || holds != wantHolds {
		t.Fatalf("usage = %d bytes and %d holds, want %d and %d", charged, holds, wantBytes, wantHolds)
	}
}

func checkFrame(t *testing.T, ref *frame.Ref, message *sip.Message, wire []byte) {
	t.Helper()
	got := ref.FrameBytes()
	if ref.Message() != message || !bytes.Equal(got, wire) || cap(got) != len(wire) || &got[0] != &wire[0] {
		t.Fatalf("retained frame changed identity, counted bytes, or extent (len %d, cap %d)", len(got), cap(got))
	}
}
