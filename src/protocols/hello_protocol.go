package protocols

// =============================================================================
// ESSENTIAL PROCESS:
// Implements the Hello Protocol handshake and packet encapsulation logic,
// constructing and unmarshaling Cap'n Proto HelloMsg and PacketEnvelope frames.
//
// DATA FLOW:
// 1. Input: TransportConnection, SocketProfile identity, and SocketConfig metadata.
// 2. Logic: Marshals sender identity and advertised endpoints into Cap'n Proto messages;
//    unmarshals incoming handshake frames or packet envelopes.
// 3. Output: Verified schemas.HelloMsg or unpacked payload bytes.
//
// KEY PARAMETERS:
// - HelloProtocol: Protocol implementation struct.
// - schemas.HelloMsg: Cap'n Proto root struct conveying node and service identity.
// =============================================================================

import (
	"capnproto.org/go/capnp/v3"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/models"
	"github.com/Bastien-Antigravity/safe-socket/src/schemas"
	"github.com/Bastien-Antigravity/safe-socket/src/utils"
)

// HelloProtocol implements the "Initiate" logic.
type HelloProtocol struct{}

// -----------------------------------------------------------------------------

func NewHelloProtocol() interfaces.Protocol {
	return &HelloProtocol{}
}

// -----------------------------------------------------------------------------

// Initiate executes the handshake sequence or protocol logic (Client).
func (p *HelloProtocol) Initiate(conn interfaces.TransportConnection, profile interfaces.SocketProfile, config models.SocketConfig) error {
	hostname := utils.GetMachineDetector().Hostname()

	// PublicIP is optional for the Hello Protocol
	publicIP := config.PublicIP

	// Protocol Identity (Name) is optional at protocol level, though factory provides defaults
	appName := profile.GetName()

	// Cap'n Proto Message Construction
	msg, seg, err := capnp.NewMessage(capnp.SingleSegment(nil))
	if err != nil {
		return err
	}

	helloMsg, err := schemas.NewRootHelloMsg(seg)
	if err != nil {
		return err
	}

	// Dynamic Address Resolution from Transport
	localAddr := ""
	if a := conn.LocalAddr(); a != nil {
		localAddr = a.String()
	}
	remoteAddr := ""
	if a := conn.RemoteAddr(); a != nil {
		remoteAddr = a.String()
	}

	advertisedAddr := localAddr
	if config.ServiceAddress != "" {
		advertisedAddr = config.ServiceAddress
	}

	_ = helloMsg.SetFromName(appName)
	_ = helloMsg.SetFromHost(hostname)
	_ = helloMsg.SetFromAddress(advertisedAddr) // Advertised inbound service address
	_ = helloMsg.SetToAddress(remoteAddr)       // Target address
	_ = helloMsg.SetFromPublicIP(publicIP)

	// Marshal to bytes
	data, err := msg.Marshal()
	if err != nil {
		return err
	}

	// 1. Write Data
	_, err = conn.Write(data)
	return err
}

// -----------------------------------------------------------------------------

// WaitInitiation waits for a HelloMsg from the client and unmarshals it.
func (p *HelloProtocol) WaitInitiation(conn interfaces.TransportConnection) (*schemas.HelloMsg, error) {
	// 1. Read exact handshake frame from connection without fixed buffer truncation
	data, err := conn.ReadMessage()
	if err != nil {
		return nil, err
	}

	// 2. Unmarshal Cap'n Proto HelloMsg
	msg, err := capnp.Unmarshal(data)
	if err != nil {
		return nil, err
	}

	// Extract the root struct
	helloMsg, err := schemas.ReadRootHelloMsg(msg)
	if err != nil {
		return nil, err
	}

	return &helloMsg, nil
}

// -----------------------------------------------------------------------------

// Encapsulate wraps the user payload into a PacketEnvelope.
func (p *HelloProtocol) Encapsulate(data []byte, profile interfaces.SocketProfile, config models.SocketConfig) ([]byte, error) {
	// We use the lightweight PacketEnvelope for connectionless transport
	msg, seg, err := capnp.NewMessage(capnp.SingleSegment(nil))
	if err != nil {
		return nil, err
	}

	envelope, err := schemas.NewRootPacketEnvelope(seg)
	if err != nil {
		return nil, err
	}

	// We only send the Name (ID) to save bandwidth
	_ = envelope.SetSenderID(profile.GetName())
	_ = envelope.SetPayload(data)

	return msg.Marshal()
}

// -----------------------------------------------------------------------------

// DecapsulateSender unwraps a PacketEnvelope and returns the payload and claimed senderID
// without allocating a synthetic Cap'n Proto HelloMsg segment on the hot path.
func (p *HelloProtocol) DecapsulateSender(packet []byte) ([]byte, string, error) {
	msg, err := capnp.Unmarshal(packet)
	if err != nil {
		return nil, "", err
	}

	envelope, err := schemas.ReadRootPacketEnvelope(msg)
	if err != nil {
		return nil, "", err
	}

	payload, err := envelope.Payload()
	if err != nil {
		return nil, "", err
	}

	senderID, err := envelope.SenderID()
	if err != nil {
		return nil, "", err
	}

	return payload, senderID, nil
}

// -----------------------------------------------------------------------------

// Decapsulate unwraps a PacketEnvelope and returns the payload alongside a minimal HelloMsg.
func (p *HelloProtocol) Decapsulate(packet []byte) ([]byte, *schemas.HelloMsg, error) {
	payload, senderID, err := p.DecapsulateSender(packet)
	if err != nil {
		return nil, nil, err
	}
	return payload, BuildHelloMsgFromSender(senderID), nil
}

// -----------------------------------------------------------------------------

// BuildHelloMsgFromSender constructs a minimal Cap'n Proto HelloMsg populated with senderID.
func BuildHelloMsgFromSender(senderID string) *schemas.HelloMsg {
	_, metaSeg, _ := capnp.NewMessage(capnp.SingleSegment(nil))
	helloMsg, _ := schemas.NewRootHelloMsg(metaSeg)
	_ = helloMsg.SetFromName(senderID)
	return &helloMsg
}
