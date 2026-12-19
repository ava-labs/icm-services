// Copyright (C) 2024, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package aggregator

import (
	"errors"
	"math"
	"sync"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/avalanchego/utils/crypto/bls"
	"github.com/ava-labs/avalanchego/utils/units"
	lru "github.com/hashicorp/golang-lru/v2"
)

const (
	// maxCachedSignaturesPerMessage is the most signatures cached for one message. Which messages
	// are cached, for which validator set and with what quorum is chosen by whoever requests
	// signatures, so without a limit a single message could hold a signature from every validator
	// of the largest validator set. A request still uses every signature it collects. Once a
	// message has this many cached, each further one replaces the one cached the longest ago.
	maxCachedSignaturesPerMessage = 256

	// maxSignatureCacheBytes is the most memory the cache takes, whatever number of messages it
	// is configured to hold. The least recently used messages are evicted to stay within it.
	maxSignatureCacheBytes = 64 * units.MiB

	// cachedSignatureBytes is the memory one cached signature takes.
	cachedSignatureBytes = len(PublicKeyBytes{}) + len(SignatureBytes{})

	// cachedMessageOverheadBytes is an upper bound on the memory a cached message takes besides
	// its signatures and its share of the LRU's index: the LRU's entry for it, its
	// cachedMessage, and the allocator rounding up the size of its signatures.
	cachedMessageOverheadBytes = 288

	// cachedMessageIndexBytes is an upper bound on the memory the LRU's index takes for each
	// message it has held at once since it was last rebuilt. The index is a map. A map keeps the
	// memory of its largest size after keys are removed, and it grows further, without a known
	// limit, as keys go on being inserted and removed. Add therefore rebuilds the index before
	// either effect can take it past this allowance. Between rebuilds, the index was measured to
	// take at most about 250 bytes for each such message.
	cachedMessageIndexBytes = 320

	// maxIndexTurnovers is how many times over the messages in the index may be replaced before
	// Add rebuilds it. cachedMessageIndexBytes was measured with this value, and a larger one
	// would let the index grow further before it is rebuilt.
	maxIndexTurnovers = 8
)

// cachedSignature is one validator's signature of a message.
type cachedSignature struct {
	pubKey    PublicKeyBytes
	signature SignatureBytes
}

// cachedMessage holds the signatures cached for one message. They are kept in a slice rather
// than a map so that the memory they take is known exactly: it is the slice's capacity.
type cachedMessage struct {
	sigs []cachedSignature
	// Once sigs is full, the index of the signature cached the longest ago, which is the one
	// that the next signature from another validator replaces.
	oldest int
}

type SignatureCache struct {
	// Warp message ID to the signatures cached for that message.
	signatures *lru.Cache[ids.ID, *cachedMessage]
	// The most messages [SignatureCache.signatures] can hold.
	maxMessages int
	// The memory taken by the cached messages, not counting the LRU's index.
	bytes int
	// The most messages the LRU's index has held at once since it was last rebuilt. This, not
	// the current number of messages, is what the index's memory depends on.
	indexedMessages int
	// The number of messages removed from the LRU's index since it was last rebuilt.
	removedMessages int
	// The most memory the cached messages and the index may take together.
	maxBytes int
	// The most signatures kept for one message.
	maxSignaturesPerMessage int
	// Guards the fields above. The LRU synchronizes its own entries but not the messages it
	// stores, which Add writes to and Get copies.
	mu sync.Mutex
}

type PublicKeyBytes [bls.PublicKeyLen]byte
type SignatureBytes [bls.SignatureLen]byte

// NewSignatureCache returns a cache of the signatures collected for at most [size] messages.
// The cache also keeps at most maxCachedSignaturesPerMessage signatures for each message and
// takes at most maxSignatureCacheBytes of memory, so that its memory use does not depend on
// [size] or on the size of the validator sets that sign the cached messages.
func NewSignatureCache(size uint64) (*SignatureCache, error) {
	return newSignatureCache(size, maxSignatureCacheBytes, maxCachedSignaturesPerMessage)
}

func newSignatureCache(size uint64, maxBytes int, maxSignaturesPerMessage int) (*SignatureCache, error) {
	if size > math.MaxInt {
		return nil, errors.New("cache size too big")
	}

	c := &SignatureCache{
		maxMessages:             int(size),
		maxBytes:                maxBytes,
		maxSignaturesPerMessage: maxSignaturesPerMessage,
	}
	signatureCache, err := c.newLRU()
	if err != nil {
		return nil, err
	}
	c.signatures = signatureCache
	return c, nil
}

func (c *SignatureCache) newLRU() (*lru.Cache[ids.ID, *cachedMessage], error) {
	// The callback runs for every message that leaves the cache, whether the LRU evicts it to
	// make room for another message or Add removes it to stay within the byte budget. Both
	// happen inside Add, with the lock held.
	return lru.NewWithEvict(c.maxMessages, func(_ ids.ID, msg *cachedMessage) {
		c.bytes -= cachedMessageBytes(msg.sigs)
		c.removedMessages++
		// The LRU goes on referring to the last message it evicted. Let go of the signatures,
		// so that it does not keep them in memory after they have stopped being counted.
		msg.sigs = nil
	})
}

// cachedMessageBytes returns the memory a cached message with signatures [sigs] takes, not
// counting its share of the LRU's index.
func cachedMessageBytes(sigs []cachedSignature) int {
	return cachedMessageOverheadBytes + cap(sigs)*cachedSignatureBytes
}

// totalBytes returns the memory taken by the cached messages and the LRU's index.
func (c *SignatureCache) totalBytes() int {
	return c.bytes + c.indexedMessages*cachedMessageIndexBytes
}

// rebuildIndex moves the cached messages, least recently used first, to a new LRU, whose index
// is only as large as they need.
func (c *SignatureCache) rebuildIndex() {
	rebuilt, err := c.newLRU()
	if err != nil {
		// newLRU only fails for a size that the constructor already rejected.
		return
	}
	for _, msgID := range c.signatures.Keys() {
		msg, _ := c.signatures.Peek(msgID)
		rebuilt.Add(msgID, msg)
	}
	c.signatures = rebuilt
	c.indexedMessages = rebuilt.Len()
	c.removedMessages = 0
}

// Get returns a copy of the signatures cached for [msgID]. The cached signatures themselves are
// never handed out: [SignatureCache.Add] keeps writing to them.
func (c *SignatureCache) Get(msgID ids.ID) (map[PublicKeyBytes]SignatureBytes, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	msg, ok := c.signatures.Get(msgID)
	if !ok {
		return nil, false
	}
	sigs := make(map[PublicKeyBytes]SignatureBytes, len(msg.sigs))
	for _, sig := range msg.sigs {
		sigs[sig.pubKey] = sig.signature
	}
	return sigs, true
}

// Add caches [signature] as the signature of [msgID] by the validator with key [pubKey]. If the
// message already has maxCachedSignaturesPerMessage signatures from other validators, the new
// one replaces the one cached the longest ago. Adding a signature can evict the least recently
// used messages.
func (c *SignatureCache) Add(
	msgID ids.ID,
	pubKey PublicKeyBytes,
	signature SignatureBytes,
) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Get also marks the message as the most recently used, so it is the last to be evicted below.
	msg, ok := c.signatures.Get(msgID)
	if !ok {
		msg = &cachedMessage{}
	}
	for i := range msg.sigs {
		if msg.sigs[i].pubKey == pubKey {
			msg.sigs[i].signature = signature
			return
		}
	}
	if len(msg.sigs) >= c.maxSignaturesPerMessage {
		// Replacing rather than refusing means that a message's cached signatures follow the
		// validators that the latest requests for it collected from, and that a request made
		// against a different validator set cannot use up the message's room for good.
		if len(msg.sigs) > 0 {
			msg.sigs[msg.oldest] = cachedSignature{pubKey: pubKey, signature: signature}
			msg.oldest = (msg.oldest + 1) % len(msg.sigs)
		}
		return
	}

	if ok {
		c.bytes -= cachedMessageBytes(msg.sigs)
	}
	msg.sigs = append(msg.sigs, cachedSignature{pubKey: pubKey, signature: signature})
	c.bytes += cachedMessageBytes(msg.sigs)
	if !ok {
		// This evicts the least recently used message if the cache already holds its maximum
		// number of messages.
		c.signatures.Add(msgID, msg)
		c.indexedMessages = max(c.indexedMessages, c.signatures.Len())
	}

	for c.totalBytes() > c.maxBytes {
		if _, _, removed := c.signatures.RemoveOldest(); !removed {
			break
		}
	}
	// Removing messages does not shrink the index, and makes it grow over time. Replace it once
	// it is twice as large as the remaining messages need, or once its messages have been
	// replaced maxIndexTurnovers times over, so that it stays within the memory counted for it.
	if c.signatures.Len() < c.indexedMessages/2 || c.removedMessages >= maxIndexTurnovers*c.indexedMessages {
		c.rebuildIndex()
	}
}
