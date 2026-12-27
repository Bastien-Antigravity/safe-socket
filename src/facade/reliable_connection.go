package facade

// =============================================================================
// ESSENTIAL PROCESS:
// Implements a lightweight Reliable UDP (RUDP) framing layer over connectionless transports,
// providing sequencing, ACKs, retransmission, and duplicate packet deduplication.
//
// DATA FLOW:
// 1. Input: Application payloads written to UDP transport streams.
// 2. Logic: Prepends 17-byte RUDP headers with Sequence/Ack numbers, manages retransmission
//    timers, and deduplicates incoming packets using monotonic sequence tracking.
// 3. Output: In-order, reliable delivery of UDP datagram payloads.
//
// KEY PARAMETERS:
// - RudpHeaderSize: Fixed 17-byte reliability header prepended to datagrams.
// =============================================================================

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/transports"
)

// RUDP Header Constants
const (
	RudpHeaderSize     = 17
	RudpTypeData       = 0
	RudpTypeAck        = 1
	rudpMaxWindow      = 256
	rudpMaxPayloadSize = 65535 - RudpHeaderSize
)

// ErrDeliveryFailed is returned when a reliable UDP packet exceeds max retransmissions
// and transitions the connection into a terminal failed state.
var ErrDeliveryFailed = errors.New("reliable UDP delivery failed: max retransmissions exceeded")

// ReliableConnection wraps an unreliable transport (UDP) to provide:
// - Sequence numbers and in-order sliding-window delivery
// - Acknowledgments (ACKs) and bounded in-flight retransmissions
// - Duplicate suppression and terminal ErrDeliveryFailed reporting
type ReliableConnection struct {
	interfaces.TransportConnection

	nextSeq         uint64
	expectedRecvSeq uint64
	lastRemoteSeq   uint64

	unacked    map[uint64]*pendingPacket
	reorderBuf map[uint64][]byte
	readyQueue [][]byte

	mu          sync.Mutex
	writeMu     sync.Mutex
	readMu      sync.Mutex
	readScratch []byte
	windowCond  *sync.Cond
	stopRetry   chan struct{}
	retryDone   chan struct{}
	closeOnce   sync.Once
	closed      bool
	terminalErr error

	retryInterval time.Duration
	maxRetries    int
}

type pendingPacket struct {
	data    []byte
	sentAt  time.Time
	retries int
}

// -----------------------------------------------------------------------------

func NewReliableConnection(conn interfaces.TransportConnection) *ReliableConnection {
	rc := &ReliableConnection{
		TransportConnection: conn,
		unacked:             make(map[uint64]*pendingPacket),
		reorderBuf:          make(map[uint64][]byte),
		readScratch:         make([]byte, 65535),
		stopRetry:           make(chan struct{}),
		retryDone:           make(chan struct{}),
		retryInterval:       150 * time.Millisecond,
		maxRetries:          15, // High resilience
		nextSeq:             1,  // 0 is "No ACK"
		expectedRecvSeq:     1,
	}
	rc.windowCond = sync.NewCond(&rc.mu)
	go rc.retryLoop()
	return rc
}

// -----------------------------------------------------------------------------

func (c *ReliableConnection) Write(p []byte) (n int, err error) {
	if len(p) > rudpMaxPayloadSize {
		return 0, transports.ErrFrameTooLarge
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	c.mu.Lock()
	for len(c.unacked) >= rudpMaxWindow && c.terminalErr == nil && !c.closed {
		c.windowCond.Wait()
	}
	if c.terminalErr != nil {
		err = c.terminalErr
		c.mu.Unlock()
		return 0, err
	}
	if c.closed {
		c.mu.Unlock()
		return 0, net.ErrClosed
	}

	seq := c.nextSeq
	c.nextSeq++
	ack := c.expectedRecvSeq - 1

	// Construct RUDP Packet: [Type(1)] [Seq(8)] [Ack(8)] [Payload]
	packet := make([]byte, RudpHeaderSize+len(p))
	packet[0] = RudpTypeData
	binary.BigEndian.PutUint64(packet[1:9], seq)
	binary.BigEndian.PutUint64(packet[9:17], ack)
	copy(packet[17:], p)

	c.unacked[seq] = &pendingPacket{
		data:   packet,
		sentAt: time.Now(),
	}
	c.mu.Unlock()

	_, err = c.TransportConnection.Write(packet)
	if err != nil {
		c.mu.Lock()
		if _, stillPending := c.unacked[seq]; !stillPending {
			// An ultra-fast peer ACK already arrived and cleared seq.
			c.mu.Unlock()
			return len(p), nil
		}
		if transports.IsDeliveryUnknown(err) {
			c.terminalErr = err
			clear(c.unacked)
			c.windowCond.Broadcast()
			c.mu.Unlock()
			_ = c.TransportConnection.Close()
			return 0, err
		}
		// Definite pre-delivery failure: writeMu guarantees no higher seq was issued.
		delete(c.unacked, seq)
		c.nextSeq = seq
		c.windowCond.Broadcast()
		c.mu.Unlock()
		return 0, err
	}

	return len(p), nil
}

// -----------------------------------------------------------------------------

func (c *ReliableConnection) Read(p []byte) (n int, err error) {
	_, n, err = c.readOrdered(p, false)
	return n, err
}

// -----------------------------------------------------------------------------

func (c *ReliableConnection) ReadMessage() ([]byte, error) {
	msg, _, err := c.readOrdered(nil, true)
	return msg, err
}

// -----------------------------------------------------------------------------

func (c *ReliableConnection) readOrdered(dst []byte, allocate bool) ([]byte, int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	for {
		// 1. Deliver already-ordered contiguous frames before reading from the wire
		c.mu.Lock()
		if len(c.readyQueue) > 0 {
			front := c.readyQueue[0]
			if !allocate && len(front) > len(dst) {
				c.mu.Unlock()
				return nil, 0, io.ErrShortBuffer
			}
			c.readyQueue = c.readyQueue[1:]
			c.mu.Unlock()
			if allocate {
				return front, len(front), nil
			}
			copy(dst, front)
			return nil, len(front), nil
		}
		if c.terminalErr != nil {
			err := c.terminalErr
			c.mu.Unlock()
			return nil, 0, err
		}
		c.mu.Unlock()

		// 2. Read next datagram into pre-allocated scratch buffer
		nRaw, err := c.TransportConnection.Read(c.readScratch)
		if err != nil {
			c.mu.Lock()
			termErr := c.terminalErr
			c.mu.Unlock()
			if termErr != nil {
				return nil, 0, termErr
			}
			return nil, 0, err
		}

		if nRaw < RudpHeaderSize {
			continue // Junk packet
		}

		pType := c.readScratch[0]
		remoteSeq := binary.BigEndian.Uint64(c.readScratch[1:9])
		remoteAck := binary.BigEndian.Uint64(c.readScratch[9:17])

		c.handleRemoteAck(remoteAck)

		if pType == RudpTypeAck {
			continue
		}

		if pType != RudpTypeData || remoteSeq == 0 {
			continue
		}

		c.mu.Lock()
		// Duplicate of an already-delivered sequence number: re-ACK and skip
		if remoteSeq < c.expectedRecvSeq {
			c.mu.Unlock()
			c.sendAck(remoteSeq)
			continue
		}
		// Reject packets beyond the bounded sliding receive window
		if remoteSeq >= c.expectedRecvSeq+rudpMaxWindow {
			c.mu.Unlock()
			continue
		}

		payloadLen := nRaw - RudpHeaderSize
		payloadCopy := make([]byte, payloadLen)
		copy(payloadCopy, c.readScratch[RudpHeaderSize:nRaw])

		if remoteSeq == c.expectedRecvSeq {
			c.readyQueue = append(c.readyQueue, payloadCopy)
			c.expectedRecvSeq++
			for {
				buffered, ok := c.reorderBuf[c.expectedRecvSeq]
				if !ok {
					break
				}
				delete(c.reorderBuf, c.expectedRecvSeq)
				c.readyQueue = append(c.readyQueue, buffered)
				c.expectedRecvSeq++
			}
			if c.expectedRecvSeq-1 > c.lastRemoteSeq {
				c.lastRemoteSeq = c.expectedRecvSeq - 1
			}
		} else {
			if _, exists := c.reorderBuf[remoteSeq]; !exists {
				c.reorderBuf[remoteSeq] = payloadCopy
			}
		}
		c.mu.Unlock()

		c.sendAck(remoteSeq)
	}
}

// -----------------------------------------------------------------------------

func (c *ReliableConnection) handleRemoteAck(ack uint64) {
	if ack == 0 {
		return
	}
	c.mu.Lock()
	if _, existed := c.unacked[ack]; existed {
		delete(c.unacked, ack)
		c.windowCond.Broadcast()
	}
	c.mu.Unlock()
}

func (c *ReliableConnection) sendAck(seq uint64) {
	// [Type(1)] [Seq(8)] [Ack(8)]
	var ackPacket [RudpHeaderSize]byte
	ackPacket[0] = RudpTypeAck
	binary.BigEndian.PutUint64(ackPacket[1:9], 0)
	binary.BigEndian.PutUint64(ackPacket[9:17], seq)

	_, _ = c.TransportConnection.Write(ackPacket[:])
}

// -----------------------------------------------------------------------------

func (c *ReliableConnection) retryLoop() {
	defer close(c.retryDone)

	ticker := time.NewTicker(c.retryInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if c.performRetries() {
				return
			}
		case <-c.stopRetry:
			return
		}
	}
}

// performRetries retransmits expired unacked packets and returns true if maxRetries
// was exceeded (transitioning the connection to terminal ErrDeliveryFailed).
func (c *ReliableConnection) performRetries() bool {
	c.mu.Lock()
	now := time.Now()
	var toRetry [][]byte
	deliveryFailed := false

	for _, pkt := range c.unacked {
		if now.Sub(pkt.sentAt) >= c.retryInterval {
			pkt.retries++
			if pkt.retries > c.maxRetries {
				deliveryFailed = true
				break
			}
			pkt.sentAt = now
			toRetry = append(toRetry, pkt.data)
		}
	}

	if deliveryFailed {
		c.terminalErr = ErrDeliveryFailed
		clear(c.unacked)
		c.windowCond.Broadcast()
		c.mu.Unlock()
		_ = c.TransportConnection.Close()
		return true
	}
	c.mu.Unlock()

	for _, data := range toRetry {
		_, _ = c.TransportConnection.Write(data)
	}
	return false
}

// -----------------------------------------------------------------------------

func (c *ReliableConnection) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.windowCond.Broadcast()
		c.mu.Unlock()
		close(c.stopRetry)
	})
	err := c.TransportConnection.Close()
	<-c.retryDone
	return err
}
