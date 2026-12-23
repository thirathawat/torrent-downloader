package tracker

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"
)

// The protocol is described in https://www.bittorrent.org/beps/bep_0015.html.
const (
	udpProtocolID uint64 = 0x41727101980

	actionConnect  uint32 = 0
	actionAnnounce uint32 = 1
	actionError    uint32 = 3

	udpHeaderSize   = 8 // The action and the transaction ID of a reply.
	maxUDPReplySize = 1 << 16
)

// udpTimeouts are how long to wait for a reply before sending a request again. The
// protocol doubles the time after each attempt.
var udpTimeouts = []time.Duration{15 * time.Second, 30 * time.Second}

func announceUDP(ctx context.Context, address string, request Request, timeouts []time.Duration) (Reply, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "udp", address)
	if err != nil {
		return Reply{}, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	reply, err := exchangeUDP(conn, request, timeouts)
	if ctx.Err() != nil {
		return Reply{}, ctx.Err()
	}
	return reply, err
}

func exchangeUDP(conn net.Conn, request Request, timeouts []time.Duration) (Reply, error) {
	connection, err := requestUDP(conn, udpProtocolID, actionConnect, nil, timeouts)
	if err != nil {
		return Reply{}, err
	}
	if len(connection) < 8 {
		return Reply{}, errors.New("invalid reply: no connection ID")
	}
	connectionID := binary.BigEndian.Uint64(connection)

	body, err := requestUDP(conn, connectionID, actionAnnounce, encodeAnnounce(request), timeouts)
	if err != nil {
		return Reply{}, err
	}
	// The interval, the number of peers that are still downloading, and the number of
	// those that are complete come before the addresses.
	const peersOffset = 12
	if len(body) < peersOffset {
		return Reply{}, errors.New("invalid reply: no interval")
	}
	peers, err := parseCompactPeers(body[peersOffset:], addressSize(conn))
	if err != nil {
		return Reply{}, fmt.Errorf("invalid reply: %w", err)
	}
	return newReply(peers, int64(binary.BigEndian.Uint32(body))), nil
}

// addressSize returns the number of bytes in the IP addresses that a tracker sends,
// which depends on how the client reaches it.
func addressSize(conn net.Conn) int {
	if tracker, ok := conn.RemoteAddr().(*net.UDPAddr); ok && tracker.IP.To4() == nil {
		return net.IPv6len
	}
	return net.IPv4len
}

func encodeAnnounce(request Request) []byte {
	var event uint32
	switch request.Event {
	case Started:
		event = 2
	case Stopped:
		event = 3
	}

	body := append([]byte{}, request.InfoHash[:]...)
	body = append(body, request.PeerID[:]...)
	body = binary.BigEndian.AppendUint64(body, uint64(request.Downloaded))
	body = binary.BigEndian.AppendUint64(body, uint64(request.Left))
	body = binary.BigEndian.AppendUint64(body, 0) // Uploaded.
	body = binary.BigEndian.AppendUint32(body, event)
	body = binary.BigEndian.AppendUint32(body, 0)       // The tracker uses the IP address of the sender.
	body = append(body, request.PeerID[16:]...)         // A key that identifies the client if its address changes.
	body = binary.BigEndian.AppendUint32(body, 1<<32-1) // The tracker decides on the number of peers.
	return binary.BigEndian.AppendUint16(body, port)
}

// requestUDP sends a request until a reply arrives, and returns what follows the header
// of the reply.
func requestUDP(conn net.Conn, connectionID uint64, action uint32, body []byte, timeouts []time.Duration) ([]byte, error) {
	var transaction [4]byte
	_, _ = rand.Read(transaction[:]) // It's documented never to return an error.

	packet := binary.BigEndian.AppendUint64(nil, connectionID)
	packet = binary.BigEndian.AppendUint32(packet, action)
	packet = append(packet, transaction[:]...)
	packet = append(packet, body...)
	for _, timeout := range timeouts {
		if _, err := conn.Write(packet); err != nil {
			return nil, err
		}
		reply, err := readUDPReply(conn, action, transaction, time.Now().Add(timeout))
		if netError, ok := errors.AsType[net.Error](err); ok && netError.Timeout() {
			continue
		}
		return reply, err
	}
	return nil, errors.New("no reply")
}

// readUDPReply skips packets that belong to other transactions.
func readUDPReply(conn net.Conn, action uint32, transaction [4]byte, deadline time.Time) ([]byte, error) {
	if err := conn.SetReadDeadline(deadline); err != nil {
		return nil, err
	}
	buffer := make([]byte, maxUDPReplySize)
	for {
		size, err := conn.Read(buffer)
		if err != nil {
			return nil, err
		}
		if size < udpHeaderSize || [4]byte(buffer[4:]) != transaction {
			continue
		}
		body := buffer[udpHeaderSize:size]
		switch replyAction := binary.BigEndian.Uint32(buffer); replyAction {
		case action:
			return body, nil
		case actionError:
			return nil, fmt.Errorf("refused: %q", body)
		default:
			return nil, fmt.Errorf("invalid reply: action %d", replyAction)
		}
	}
}
