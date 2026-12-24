// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package aggregator

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/rand"
	"runtime"
	"sync"
	"testing"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/units"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testMsgID, testPubKey and testSignature return distinct values for distinct [i].
func testMsgID(i int) ids.ID {
	var id ids.ID
	binary.BigEndian.PutUint64(id[:], uint64(i)+1)
	return id
}

func testPubKey(i int) PublicKeyBytes {
	var pubKey PublicKeyBytes
	binary.BigEndian.PutUint64(pubKey[:], uint64(i)+1)
	return pubKey
}

func testSignature(i int) SignatureBytes {
	var sig SignatureBytes
	binary.BigEndian.PutUint64(sig[:], uint64(i)+1)
	return sig
}

// Get must return a snapshot. The cache keeps adding to the signatures it stores for a message,
// so handing those out would let a reader race with the next Add.
func TestSignatureCacheGetReturnsCopy(t *testing.T) {
	cache, err := NewSignatureCache(10)
	require.NoError(t, err)

	msgID := ids.GenerateTestID()
	_, ok := cache.Get(msgID)
	require.False(t, ok)

	cache.Add(msgID, PublicKeyBytes{1}, SignatureBytes{1})
	first, ok := cache.Get(msgID)
	require.True(t, ok)
	require.Equal(t, map[PublicKeyBytes]SignatureBytes{{1}: {1}}, first)

	// A later Add is not visible through a map returned earlier...
	cache.Add(msgID, PublicKeyBytes{2}, SignatureBytes{2})
	require.Len(t, first, 1)

	// ...and changing a returned map does not change the cache.
	first[PublicKeyBytes{3}] = SignatureBytes{3}
	second, ok := cache.Get(msgID)
	require.True(t, ok)
	require.Equal(t, map[PublicKeyBytes]SignatureBytes{{1}: {1}, {2}: {2}}, second)
}

// Concurrent requests for the same message read its cached signatures while responses for it
// are still being added. Run with -race, which is what detects unsynchronized access to them.
func TestSignatureCacheConcurrentAddAndGet(t *testing.T) {
	cache, err := NewSignatureCache(10)
	require.NoError(t, err)

	const (
		writers        = 4
		readers        = 4
		keysPerWriter  = 200
		readsPerReader = 200
	)
	// More signatures than a message may hold, so the writers also race to replace each other's.
	require.Greater(t, writers*keysPerWriter, maxCachedSignaturesPerMessage)
	msgID := ids.GenerateTestID()

	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			for k := range keysPerWriter {
				cache.Add(msgID, PublicKeyBytes{byte(w), byte(k)}, SignatureBytes{byte(w), byte(k)})
			}
		})
	}
	for range readers {
		wg.Go(func() {
			for range readsPerReader {
				sigs, _ := cache.Get(msgID)
				// assert, not require: FailNow must not be called off the test goroutine.
				for pubKey, sig := range sigs {
					assert.Equal(t, pubKey[:2], sig[:2])
				}
			}
		})
	}
	wg.Wait()

	sigs, ok := cache.Get(msgID)
	require.True(t, ok)
	require.Equal(t, maxCachedSignaturesPerMessage, len(sigs))
}

// A message's entry must stop growing at the per-message limit, however many validators sign
// it, so that a caller cannot make one message hold a validator set's worth of signatures.
// Beyond the limit, the latest signatures replace the earliest.
func TestSignatureCacheCapsSignaturesPerMessage(t *testing.T) {
	cache, err := NewSignatureCache(10)
	require.NoError(t, err)

	// requireCached checks that exactly the signatures numbered from first to last are cached.
	msgID := testMsgID(0)
	requireCached := func(first, last int) {
		t.Helper()
		sigs, ok := cache.Get(msgID)
		require.True(t, ok)
		// Compare lengths, not require.Len, which would print every signature on failure.
		require.Equal(t, last-first+1, len(sigs))
		for i := first; i <= last; i++ {
			require.Equal(t, testSignature(i), sigs[testPubKey(i)])
		}
	}

	added := 0
	add := func(n int) {
		for range n {
			cache.Add(msgID, testPubKey(added), testSignature(added))
			added++
		}
	}

	add(maxCachedSignaturesPerMessage)
	requireCached(0, maxCachedSignaturesPerMessage-1)
	bytes := cache.bytes

	// Each further signature replaces the one cached the longest ago, more than once around.
	add(50)
	requireCached(50, added-1)
	add(2 * maxCachedSignaturesPerMessage)
	requireCached(added-maxCachedSignaturesPerMessage, added-1)
	require.Equal(t, bytes, cache.bytes)

	// A validator that is already cached has its signature replaced in place.
	cache.Add(msgID, testPubKey(added-1), testSignature(1_000_000))
	sigs, ok := cache.Get(msgID)
	require.True(t, ok)
	require.Equal(t, maxCachedSignaturesPerMessage, len(sigs))
	require.Equal(t, testSignature(1_000_000), sigs[testPubKey(added-1)])
	require.Equal(t, bytes, cache.bytes)
}

// A request that fills a message's entry with the signatures of one validator set must not stop
// the signatures of another set from being cached for that message afterwards.
func TestSignatureCacheFullMessageStillCachesNewValidators(t *testing.T) {
	cache, err := NewSignatureCache(10)
	require.NoError(t, err)

	msgID := testMsgID(0)
	for i := range maxCachedSignaturesPerMessage {
		cache.Add(msgID, testPubKey(i), testSignature(i))
	}

	const otherSet = 1000
	for i := range 20 {
		cache.Add(msgID, testPubKey(otherSet+i), testSignature(otherSet+i))
	}
	sigs, ok := cache.Get(msgID)
	require.True(t, ok)
	require.Equal(t, maxCachedSignaturesPerMessage, len(sigs))
	for i := range 20 {
		require.Equal(t, testSignature(otherSet+i), sigs[testPubKey(otherSet+i)])
	}
}

// liveHeapBytes returns the heap in use after a full collection.
func liveHeapBytes() uint64 {
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc
}

// The memory the cache really retains must stay within its byte budget however many distinct
// messages are added, whatever the number of signatures each one has, and in whatever order
// small and large messages arrive.
func TestSignatureCacheRetainedMemoryStaysWithinBudget(t *testing.T) {
	const (
		budget = 8 * units.MiB
		// Far more messages than the budget has room for, so that only the budget limits the cache.
		maxMessages = 1 << 20
	)
	// A phase adds messages, each with the next of [signersPerMessage] signatures, until
	// [signatureBytes] of signatures have been added.
	type phase struct {
		signersPerMessage []int
		signatureBytes    int
	}
	full := []int{maxCachedSignaturesPerMessage}
	tests := []struct {
		name   string
		phases []phase
	}{
		{
			// With a single signature per message, the per-message overhead dominates.
			name:   "one signature each",
			phases: []phase{{signersPerMessage: []int{1}, signatureBytes: 4 * budget}},
		},
		{
			name: "mixed",
			phases: []phase{{
				signersPerMessage: []int{1, 3, 8, 20, 90, maxCachedSignaturesPerMessage},
				signatureBytes:    4 * budget,
			}},
		},
		{
			name:   "full",
			phases: []phase{{signersPerMessage: full, signatureBytes: 4 * budget}},
		},
		{
			// The LRU's index grows to hold many small messages, which full ones then replace.
			// The index must not go on holding memory that is no longer counted.
			name: "one signature each, then full",
			phases: []phase{
				{signersPerMessage: []int{1}, signatureBytes: 4 * budget},
				{signersPerMessage: full, signatureBytes: 4 * budget},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := liveHeapBytes()
			cache, err := newSignatureCache(maxMessages, budget, maxCachedSignaturesPerMessage)
			require.NoError(t, err)

			numMessages := 0
			for _, phase := range tt.phases {
				for added := 0; added < phase.signatureBytes; numMessages++ {
					signers := phase.signersPerMessage[numMessages%len(phase.signersPerMessage)]
					for i := range signers {
						cache.Add(testMsgID(numMessages), testPubKey(i), testSignature(i))
					}
					added += signers * cachedSignatureBytes
				}
			}

			retained := int64(liveHeapBytes()) - int64(before)
			t.Logf("retained %d of %d bytes with %d messages cached", retained, budget, cache.signatures.Len())
			require.LessOrEqual(t, retained, int64(budget))
			// The budget is used, not just respected by keeping next to nothing.
			require.Greater(t, retained, int64(budget/3))

			// The oldest message was evicted to stay within the budget and the newest is cached.
			require.False(t, cache.signatures.Contains(testMsgID(0)))
			require.True(t, cache.signatures.Contains(testMsgID(numMessages-1)))
			runtime.KeepAlive(cache)
		})
	}
}

// The cache that the aggregator builds must apply the byte budget and the per-message limit
// whatever size it is configured with.
func TestNewSignatureCacheAppliesItsLimits(t *testing.T) {
	before := liveHeapBytes()
	// The default signature-cache-size.
	cache, err := NewSignatureCache(1 << 20)
	require.NoError(t, err)

	// Add one and a half times the budget's worth of signatures, in messages that each have
	// more signatures than a message may hold.
	numMessages := 0
	for added := 0; added < maxSignatureCacheBytes*3/2; numMessages++ {
		for i := range maxCachedSignaturesPerMessage + 10 {
			cache.Add(testMsgID(numMessages), testPubKey(i), testSignature(i))
		}
		added += maxCachedSignaturesPerMessage * cachedSignatureBytes
	}

	retained := int64(liveHeapBytes()) - int64(before)
	t.Logf("retained %d of %d bytes with %d messages cached", retained, maxSignatureCacheBytes, cache.signatures.Len())
	require.LessOrEqual(t, retained, int64(maxSignatureCacheBytes))
	require.Greater(t, retained, int64(maxSignatureCacheBytes/2))
	require.LessOrEqual(t, cache.totalBytes(), maxSignatureCacheBytes)

	require.False(t, cache.signatures.Contains(testMsgID(0)))
	sigs, ok := cache.Get(testMsgID(numMessages - 1))
	require.True(t, ok)
	require.Equal(t, maxCachedSignaturesPerMessage, len(sigs))
}

// accountedBytes recomputes, from the cache's contents, the memory it should be accounting for.
func accountedBytes(c *SignatureCache) int {
	total := 0
	for _, msgID := range c.signatures.Keys() {
		msg, _ := c.signatures.Peek(msgID)
		total += cachedMessageBytes(msg.sigs)
	}
	return total
}

// Over the byte budget, the least recently used message is the one evicted, whether the budget
// is exceeded by a new message or by a cached message gaining a signature.
func TestSignatureCacheEvictsLeastRecentlyUsedOverBudget(t *testing.T) {
	// Room for exactly three messages with one signature each. The index is counted for four,
	// because it holds a fourth for a moment before the least recently used one is evicted.
	budget := 3*cachedMessageBytes(make([]cachedSignature, 1)) + 4*cachedMessageIndexBytes
	cache, err := newSignatureCache(100, budget, maxCachedSignaturesPerMessage)
	require.NoError(t, err)

	cached := func() []ids.ID {
		// Keys does not change which message is the least recently used. It lists the oldest first.
		return cache.signatures.Keys()
	}

	for i := range 3 {
		cache.Add(testMsgID(i), testPubKey(0), testSignature(0))
	}
	require.Equal(t, []ids.ID{testMsgID(0), testMsgID(1), testMsgID(2)}, cached())
	require.Equal(t, budget-cachedMessageIndexBytes, cache.totalBytes())

	// Reading message 0 makes message 1 the least recently used, so a fourth message evicts it.
	_, ok := cache.Get(testMsgID(0))
	require.True(t, ok)
	cache.Add(testMsgID(3), testPubKey(0), testSignature(0))
	require.Equal(t, []ids.ID{testMsgID(2), testMsgID(0), testMsgID(3)}, cached())
	require.Equal(t, budget, cache.totalBytes())

	// Adding a signature that message 2 already has changes nothing but makes it the most
	// recently used.
	cache.Add(testMsgID(2), testPubKey(0), testSignature(0))
	require.Equal(t, []ids.ID{testMsgID(0), testMsgID(3), testMsgID(2)}, cached())
	require.Equal(t, budget, cache.totalBytes())

	// A second signature for message 3 no longer fits beside the two others, so the least
	// recently used of them goes.
	cache.Add(testMsgID(3), testPubKey(1), testSignature(1))
	require.Equal(t, []ids.ID{testMsgID(2), testMsgID(3)}, cached())
	require.Equal(t, accountedBytes(cache), cache.bytes)
	require.LessOrEqual(t, cache.totalBytes(), budget)
	sigs, ok := cache.Get(testMsgID(3))
	require.True(t, ok)
	require.Equal(
		t,
		map[PublicKeyBytes]SignatureBytes{testPubKey(0): testSignature(0), testPubKey(1): testSignature(1)},
		sigs,
	)
}

// The cache's running total must match its contents after any mix of operations, with both
// the limit on messages and the byte budget causing evictions. A total that drifted low would
// let the cache outgrow its budget, and one that drifted high would evict everything.
func TestSignatureCacheAccountingMatchesContents(t *testing.T) {
	const (
		maxMessages             = 20
		maxSignaturesPerMessage = 16
		// A few more messages than the cache may hold, so that cached messages are added to
		// often enough to grow.
		numMessages   = 24
		numValidators = 40
	)
	// Room for half of the messages once they are full, so the limit on messages evicts while
	// they are small and the budget evicts once they have grown.
	budget := maxMessages/2*cachedMessageBytes(make([]cachedSignature, maxSignaturesPerMessage)) +
		maxMessages*cachedMessageIndexBytes
	cache, err := newSignatureCache(maxMessages, budget, maxSignaturesPerMessage)
	require.NoError(t, err)

	rng := rand.New(rand.NewSource(1))
	evictedByBudget, evictedByLimit := false, false
	for range 20_000 {
		msgID := testMsgID(rng.Intn(numMessages))
		lenBefore := cache.signatures.Len()
		wasCached := cache.signatures.Contains(msgID)
		cache.Add(msgID, testPubKey(rng.Intn(numValidators)), testSignature(rng.Intn(1000)))
		if rng.Intn(4) == 0 {
			cache.Get(testMsgID(rng.Intn(numMessages)))
		}

		require.Equal(t, accountedBytes(cache), cache.bytes)
		require.LessOrEqual(t, cache.totalBytes(), budget)
		require.LessOrEqual(t, cache.signatures.Len(), maxMessages)
		// The index is counted for at least the messages it holds, and is rebuilt before it is
		// counted for more than twice as many or its messages have been replaced too often.
		require.GreaterOrEqual(t, cache.indexedMessages, cache.signatures.Len())
		require.LessOrEqual(t, cache.indexedMessages, 2*cache.signatures.Len()+1)
		require.Less(t, cache.removedMessages, maxIndexTurnovers*cache.indexedMessages)
		for _, msgID := range cache.signatures.Keys() {
			msg, _ := cache.signatures.Peek(msgID)
			require.LessOrEqual(t, len(msg.sigs), maxSignaturesPerMessage)
		}

		switch lenAfter := cache.signatures.Len(); {
		case lenAfter < lenBefore:
			evictedByBudget = true
		case !wasCached && lenBefore == maxMessages && lenAfter == maxMessages:
			evictedByLimit = true
		}
	}
	require.True(t, evictedByBudget)
	require.True(t, evictedByLimit)
}

// requireSameMessages checks that [cache] holds exactly [want], in order of eviction, each with
// the single signature it was added with by addSmall.
func requireSameMessages(t *testing.T, cache *SignatureCache, want []int) {
	t.Helper()
	wantIDs := make([]ids.ID, len(want))
	for i, n := range want {
		wantIDs[i] = testMsgID(n)
		msg, ok := cache.signatures.Peek(testMsgID(n))
		require.True(t, ok)
		require.Equal(t, []cachedSignature{{pubKey: testPubKey(n), signature: testSignature(n)}}, msg.sigs)
	}
	require.Equal(t, wantIDs, cache.signatures.Keys())
	require.Equal(t, accountedBytes(cache), cache.bytes)
}

func addSmall(cache *SignatureCache, n int) {
	cache.Add(testMsgID(n), testPubKey(n), testSignature(n))
}

// Evicting messages does not shrink the LRU's index, so once the cache holds fewer than half of
// the messages the index grew to, the index is rebuilt. The messages that remain, their
// signatures and their order of eviction must be unchanged by that.
func TestSignatureCacheRebuildsIndexAfterShrinking(t *testing.T) {
	const smallMessages = 100
	small := cachedMessageBytes(make([]cachedSignature, 1))
	// Room for the small messages and their index, and no more.
	budget := smallMessages * (small + cachedMessageIndexBytes)
	cache, err := newSignatureCache(1000, budget, maxCachedSignaturesPerMessage)
	require.NoError(t, err)

	for i := range smallMessages {
		addSmall(cache, i)
	}
	require.Equal(t, smallMessages, cache.signatures.Len())
	require.Equal(t, smallMessages, cache.indexedMessages)
	index := cache.signatures

	// One message growing to take most of the budget evicts most of the small ones.
	large := smallMessages
	for i := range maxCachedSignaturesPerMessage {
		cache.Add(testMsgID(large), testPubKey(i), testSignature(i))
	}
	remaining := cache.signatures.Len()
	require.Less(t, remaining, smallMessages/2)
	require.Greater(t, remaining, 1)
	require.NotSame(t, index, cache.signatures)
	require.LessOrEqual(t, cache.indexedMessages, 2*remaining+1)
	require.LessOrEqual(t, cache.totalBytes(), budget)

	// The survivors are the most recently added small messages, still in order of use, followed
	// by the large one, each with the signatures it had.
	var survivors []int
	for i := smallMessages - (remaining - 1); i < smallMessages; i++ {
		survivors = append(survivors, i)
	}
	sigs, ok := cache.Get(testMsgID(large))
	require.True(t, ok)
	require.Equal(t, maxCachedSignaturesPerMessage, len(sigs))
	require.Equal(t, testMsgID(large), cache.signatures.Keys()[remaining-1])
	// Dropping the large message leaves exactly the surviving small ones.
	cache.signatures.Remove(testMsgID(large))
	requireSameMessages(t, cache, survivors)
}

// The index also grows as messages go on being added and evicted, so it is rebuilt each time
// its messages have been replaced maxIndexTurnovers times over, again without changing what is
// cached or the order of eviction.
func TestSignatureCacheRebuildsIndexPeriodically(t *testing.T) {
	const maxMessages = 10
	cache, err := newSignatureCache(maxMessages, units.MiB, maxCachedSignaturesPerMessage)
	require.NoError(t, err)

	for i := range maxMessages {
		addSmall(cache, i)
	}
	index := cache.signatures

	// Every further message evicts the least recently used one. The index is left alone until
	// the last of maxIndexTurnovers turnovers.
	next := maxMessages
	for range maxIndexTurnovers*maxMessages - 1 {
		addSmall(cache, next)
		next++
		require.Same(t, index, cache.signatures)
	}
	addSmall(cache, next)
	next++
	require.NotSame(t, index, cache.signatures)
	require.Zero(t, cache.removedMessages)
	require.Equal(t, maxMessages, cache.indexedMessages)

	var want []int
	for i := next - maxMessages; i < next; i++ {
		want = append(want, i)
	}
	requireSameMessages(t, cache, want)

	// The rebuilt index still evicts the least recently used message first.
	addSmall(cache, next)
	requireSameMessages(t, cache, append(want[1:], next))
}

// The memory counted for the cache must cover what it really takes when the LRU's index is at
// its largest, which is just before Add rebuilds it.
func TestSignatureCacheCountsIndexAtItsLargest(t *testing.T) {
	// How large the index gets depends on how full its map happens to be at a given number of
	// messages. These are sizes at which it gets large enough that the messages would not be
	// covered without the memory counted for the index.
	for _, maxMessages := range []int{300, 2_200, 17_141} {
		t.Run(fmt.Sprint(maxMessages), func(t *testing.T) {
			before := liveHeapBytes()
			// With no byte budget to speak of, only the limit on messages evicts.
			cache, err := newSignatureCache(uint64(maxMessages), math.MaxInt, maxCachedSignaturesPerMessage)
			require.NoError(t, err)

			next := 0
			for ; next < maxMessages; next++ {
				addSmall(cache, next)
			}
			for range 3 {
				// Replace the messages until one more replacement would rebuild the index.
				for cache.removedMessages < maxIndexTurnovers*maxMessages-1 {
					addSmall(cache, next)
					next++
				}
				retained := int64(liveHeapBytes()) - int64(before)
				t.Logf(
					"retained %d, counted %d, of which %d for the index (%d messages)",
					retained, cache.totalBytes(), cache.totalBytes()-cache.bytes, cache.signatures.Len(),
				)
				require.LessOrEqual(t, retained, int64(cache.totalBytes()))

				addSmall(cache, next)
				next++
				require.Zero(t, cache.removedMessages)
			}
			runtime.KeepAlive(cache)
		})
	}
}
