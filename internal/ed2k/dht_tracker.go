package goed2k

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/asdfgh129/gobitmule/internal/ed2k/internal/logx"
	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
	kadproto "github.com/asdfgh129/gobitmule/internal/ed2k/protocol/kad"
)

type DHTTracker struct {
	mu                  sync.Mutex
	conn                *net.UDPConn
	sharedConn          bool // conn is owned by ServerUDP; do not bind or close it here
	listenPort          int
	searchTimeout       time.Duration
	combiner            kadproto.PacketCombiner
	selfID              kadproto.ID
	udpVerifyKey        uint32 // sender/receiver key advertised in Kad2 UDP headers
	node                *kadNodeImpl
	nodes               map[string]*KadRoutingNode
	table               *kadRoutingTable
	rpc                 *kadRPCManager
	sourceIndex         map[string]map[string]kadproto.SearchEntry
	keywordIndex        map[string]map[string]kadproto.SearchEntry
	notesIndex          map[string]map[string]kadproto.SearchEntry
	stopCh              chan struct{}
	startOnce           sync.Once
	closeOnce           sync.Once
	lastBootstrap       time.Time
	lastRefresh         time.Time
	lastFirewalledCheck time.Time
	firewalled          bool
	externalIPs         []uint32
	storagePoint        *net.UDPAddr
	// #7: KAD buddy support for firewalled nodes. buddyTCPPort is the port we
	// advertise when a peer asks us to be its buddy; onCallback relays a buddy
	// callback request to the session so the peer can be dialed.
	buddyTCPPort int
	buddyAddr    *net.UDPAddr
	// buddyPeerTCP is the TCP address of the node we act as buddy for, learned
	// from KADEMLIA_FINDBUDDY_REQ. A KADEMLIA_CALLBACK_REQ is forwarded to it
	// through OP_CALLBACK instead of dialing the requester ourselves.
	buddyPeerTCP    *net.TCPAddr
	onCallback      func(protocol.Endpoint)
	onBuddyCallback func(buddy *net.TCPAddr, check, file [16]byte, requester protocol.Endpoint)
	// callbackSent throttles KADEMLIA_CALLBACK_REQ per (buddy, file) so a
	// repeated search answer does not spam the relay.
	callbackSent map[string]struct{}
}

func NewDHTTracker(listenPort int, timeout time.Duration) *DHTTracker {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	selfID := kadproto.NewID(protocol.Invalid)
	if randomID, err := protocol.RandomHash(false); err == nil {
		selfID = kadproto.NewID(randomID)
	}
	var keyBytes [4]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		keyBytes[0] = byte(time.Now().UnixNano())
		keyBytes[1] = byte(time.Now().UnixNano() >> 8)
		keyBytes[2] = byte(time.Now().UnixNano() >> 16)
		keyBytes[3] = byte(time.Now().UnixNano() >> 24)
	}
	tracker := &DHTTracker{
		listenPort:    listenPort,
		searchTimeout: timeout,
		selfID:        selfID,
		udpVerifyKey:  binary.LittleEndian.Uint32(keyBytes[:]),
		nodes:         make(map[string]*KadRoutingNode),
		table:         newKadRoutingTable(selfID, 10),
		rpc:           newKadRPCManager(),
		sourceIndex:   make(map[string]map[string]kadproto.SearchEntry),
		keywordIndex:  make(map[string]map[string]kadproto.SearchEntry),
		notesIndex:    make(map[string]map[string]kadproto.SearchEntry),
		stopCh:        make(chan struct{}),
		firewalled:    true,
		externalIPs:   make([]uint32, 0, 2),
	}
	tracker.rpc.shortTimeout = timeout / 4
	if tracker.rpc.shortTimeout < 500*time.Millisecond {
		tracker.rpc.shortTimeout = 500 * time.Millisecond
	}
	tracker.rpc.timeout = timeout
	tracker.node = newKadNodeImpl(tracker)
	return tracker
}

// AttachUDPConn makes KAD2 use an already bound eD2k UDP socket. eMule runs
// server UDP and KAD2 on the same port with one demultiplexing socket; binding
// twice makes one of them fall back to an ephemeral port, so prefer sharing.
// The tracker never closes a connection attached this way.
func (t *DHTTracker) AttachUDPConn(conn *net.UDPConn) error {
	if conn == nil {
		return errors.New("dht tracker: nil shared udp conn")
	}
	t.startOnce.Do(func() {
		t.conn = conn
		t.sharedConn = true
		if udpAddr, ok := conn.LocalAddr().(*net.UDPAddr); ok {
			t.setListenPort(udpAddr.Port)
		}
		// The dedicated read loop normally drives KAD ticks. With a shared
		// socket the ServerUDP receive loop feeds us packets, so keep a
		// timer-only loop for traversal/timeouts.
		go t.tickLoop()
	})
	return nil
}

// HandleDatagram processes a KAD2 datagram received by a shared UDP socket.
func (t *DHTTracker) HandleDatagram(datagram []byte, addr *net.UDPAddr) {
	if len(datagram) == 0 || addr == nil {
		return
	}
	t.processDatagram(datagram, normalizeUDPAddr(addr))
}

func (t *DHTTracker) Start() error {
	var err error
	t.startOnce.Do(func() {
		port := t.ListenPort()
		conn, listenErr := net.ListenUDP("udp", &net.UDPAddr{Port: port})
		if listenErr != nil && port > 0 {
			// Multiple engines in one daemon can claim the same configured UDP
			// port; fall back to ephemeral so KAD still works for this engine.
			logx.Debug("kad udp port busy, falling back to ephemeral", "port", port, "err", listenErr)
			conn, listenErr = net.ListenUDP("udp", &net.UDPAddr{Port: 0})
		}
		if listenErr != nil {
			err = listenErr
			return
		}
		t.conn = conn
		if udpAddr, ok := conn.LocalAddr().(*net.UDPAddr); ok {
			t.setListenPort(udpAddr.Port)
		}
		go t.readLoop()
	})
	return err
}

func (t *DHTTracker) Close() {
	t.closeOnce.Do(func() {
		close(t.stopCh)
		if t.conn != nil && !t.sharedConn {
			_ = t.conn.Close()
		}
	})
}

func (t *DHTTracker) AddNode(addr *net.UDPAddr) {
	if addr == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	key := addr.String()
	node := t.nodes[key]
	if node == nil {
		node = &KadRoutingNode{}
		t.nodes[key] = node
	}
	node.Addr = addr
	node.Seed = true
	node.LastSeen = time.Now()
}

func (t *DHTTracker) AddNodes(addrs ...*net.UDPAddr) {
	for _, addr := range addrs {
		t.AddNode(addr)
	}
}

// ProbeNode sends a KAD2 HELLO to a bootstrap contact whose KadID is unknown.
// The reply teaches us its ID, version and UDP verify key, which are required
// to encrypt later requests to it.
func (t *DHTTracker) ProbeNode(addr *net.UDPAddr) {
	if addr == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	node := t.nodes[addr.String()]
	if node == nil {
		node = &KadRoutingNode{Addr: normalizeUDPAddr(addr)}
		t.nodes[node.Key()] = node
	}
	t.maybeSendHelloLocked(node)
}

func (t *DHTTracker) LoadNodesDat(path string) error {
	nodes, err := kadproto.LoadNodesDat(path)
	if err != nil {
		return err
	}
	return t.ApplyNodesDat(nodes)
}

func (t *DHTTracker) ApplyNodesDat(nodes *kadproto.NodesDat) error {
	if nodes == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	haveVerified := false
	loaded := make([]*KadRoutingNode, 0, len(nodes.Contacts))
	for _, entry := range nodes.Contacts {
		addr := udpAddrFromKad(entry.Endpoint)
		node := t.addOrUpdateNodeLocked(entry.ID, addr, entry.Endpoint.TCPPort, entry.Version, true)
		if node == nil {
			continue
		}
		loaded = append(loaded, node)
		if nodes.BootstrapEdition == 1 {
			t.table.AddRouterNode(addr)
			continue
		}
		if entry.Verified {
			haveVerified = true
			t.table.NodeSeen(node)
		} else {
			t.table.HeardAbout(node)
		}
	}
	if nodes.BootstrapEdition == 0 && len(loaded) > 0 && !haveVerified {
		for _, node := range loaded {
			t.table.NodeSeen(node)
		}
	}
	return nil
}

func (t *DHTTracker) SearchSources(hash protocol.Hash, size int64, cb func([]kadproto.SearchEntry)) bool {
	if cb == nil || size <= 0 {
		return false
	}
	if err := t.Start(); err != nil {
		logx.Debug("dht source search start failed", "hash", hash.String(), "err", err)
		return false
	}
	t.mu.Lock()
	if len(t.nodes) == 0 && len(t.table.RouterNodes()) == 0 {
		t.mu.Unlock()
		logx.Debug("dht source search skipped: no bootstrap nodes", "hash", hash.String())
		return false
	}
	t.mu.Unlock()
	logx.Debug("dht source search started", "hash", hash.String(), "size", size)
	return t.node.searchSources(hash, size, cb)
}

func (t *DHTTracker) tick() {
	if t.node != nil {
		t.node.tick()
	}
}

// tickLoop keeps traversal/timeouts alive when the socket is shared with
// ServerUDP (its receive loop cannot drive tick() in that case).
func (t *DHTTracker) tickLoop() {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-t.stopCh:
			return
		case <-tick.C:
			t.tick()
		}
	}
}

func (t *DHTTracker) readLoop() {
	buffer := make([]byte, 8192)
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		// Drive RPC timeouts/traversals from the same goroutine as packet
		// processing. A busy KAD peer can keep ReadFromUDP returning forever,
		// which used to starve tick() and leave source searches unfinished.
		select {
		case <-t.stopCh:
			return
		case <-tick.C:
			t.tick()
		default:
		}
		if t.conn == nil {
			return
		}
		_ = t.conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, addr, err := t.conn.ReadFromUDP(buffer)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			if errorsIsClosed(err) {
				return
			}
			continue
		}
		t.processDatagram(buffer[:n], normalizeUDPAddr(addr))
	}
}

func (t *DHTTracker) processDatagram(packet []byte, addr *net.UDPAddr) {
	// Kad2 peers obfuscate every UDP packet. Learn their verify key from
	// the encrypted header so later requests can be encrypted with it.
	encrypted := false
	if plain, senderKey, ok := kadproto.DecryptDatagram(packet, t.selfID, t.udpVerifyKey); ok {
		packet = plain
		encrypted = true
		t.rememberUDPKey(addr, senderKey)
	}
	// Packet-level observability: with -debug, distinguish "no packet"
	// from "packet arrived but failed to decode". opcode 0 / len<2 means
	// a malformed or non-KAD datagram.
	recvOpcode := byte(0)
	if len(packet) >= 2 {
		recvOpcode = packet[1]
	}
	logx.Debug("kad udp recv", "from", addr.String(), "bytes", len(packet),
		"header", recvOpcode, "encrypted", encrypted)
	opcode, message, err := t.combiner.Unpack(packet)
	if err != nil {
		logx.Debug("kad udp recv decode failed", "from", addr.String(),
			"bytes", len(packet), "err", err.Error())
		return
	}
	switch opcode {
	case kadproto.SearchResOp:
		t.node.processSearchRes(addr, *(message.(*kadproto.SearchRes)))
	case kadproto.SearchSrcReqOp:
		t.node.processSearchSourcesReq(addr, *(message.(*kadproto.SearchSourcesReq)))
	case kadproto.SearchKeysReqOp:
		t.node.processSearchKeysReq(addr, *(message.(*kadproto.SearchKeysReq)))
	case kadproto.BootstrapResOp:
		t.node.processBootstrapRes(addr, *(message.(*kadproto.BootstrapRes)))
	case kadproto.ResOp:
		t.node.processFindRes(addr, *(message.(*kadproto.Res)))
	case kadproto.HelloReqOp:
		t.node.processHelloReq(addr, *(message.(*kadproto.Hello)))
	case kadproto.HelloResOp:
		t.node.processHelloRes(addr, *(message.(*kadproto.Hello)))
	case kadproto.BootstrapReqOp:
		t.node.processBootstrapReq(addr)
	case kadproto.ReqOp:
		t.node.processFindReq(addr, *(message.(*kadproto.Req)))
	case kadproto.PublishSourceReqOp:
		t.node.processPublishSourcesReq(addr, *(message.(*kadproto.PublishSourcesReq)))
	case kadproto.PublishKeysReqOp:
		t.node.processPublishKeysReq(addr, *(message.(*kadproto.PublishKeysReq)))
	case kadproto.PublishNotesReqOp:
		t.node.processPublishNotesReq(addr, *(message.(*kadproto.PublishNotesReq)))
	case kadproto.PublishResOp:
		t.node.processPublishRes(addr, *(message.(*kadproto.PublishRes)))
	case kadproto.PublishNotesResOp:
		t.node.processPublishNotesRes(addr, *(message.(*kadproto.PublishNotesRes)))
	case kadproto.PingOp:
		t.node.processPing(addr)
	case kadproto.PongOp:
		t.node.processPong(addr, *(message.(*kadproto.Pong)))
	case kadproto.FirewalledReqOp:
		t.node.processFirewalledReq(addr, *(message.(*kadproto.FirewalledReq)))
	case kadproto.LegacyFirewalledReqOp:
		legacy := *(message.(*kadproto.LegacyFirewalledReq))
		t.node.processLegacyFirewalledReq(addr, legacy)
	case kadproto.FirewalledResOp:
		t.node.processFirewalledRes(addr, *(message.(*kadproto.FirewalledRes)))
	case kadproto.FirewalledUdpOp:
		t.node.processFirewalledUDP(addr, *(message.(*kadproto.FirewalledUDP)))
	case kadproto.SearchNotesReqOp:
		t.node.processSearchNotesReq(addr, *(message.(*kadproto.SearchNotesReq)))
	case kadproto.SearchNotesResOp, kadproto.HelloResAckOp, kadproto.PublishResAckOp:
		return
	case kadproto.FindBuddyReqOp:
		// #7: a peer asks us to be its buddy. Reply with our TCP port and
		// remember its UDP + TCP address so callbacks can be forwarded.
		req := message.(*kadproto.FindBuddyReq)
		t.mu.Lock()
		t.buddyAddr = addr
		t.buddyPeerTCP = &net.TCPAddr{IP: addr.IP, Port: int(req.TCPPort)}
		port := t.buddyTCPPort
		t.mu.Unlock()
		_, _ = t.writePacket(addr, kadproto.FindBuddyRes{TCPPort: uint16(port)})
		logx.Debug("kad find-buddy request", "from", addr.String(), "peerTCP", req.TCPPort, "answeredPort", port)
	case kadproto.FindBuddyResOp:
		res := message.(*kadproto.FindBuddyRes)
		t.mu.Lock()
		t.buddyAddr = addr
		t.mu.Unlock()
		logx.Debug("kad find-buddy response", "from", addr.String(), "peerTCP", res.TCPPort)
	case kadproto.CallbackReqOp:
		// #7: somebody wants to reach our buddy. Forward <check><file><ip><port>
		// over the buddy's TCP connection (eMule Process_KADEMLIA_CALLBACK_REQ);
		// the requester TCP port rides in the packet, its IP is the UDP source.
		req := message.(*kadproto.CallbackReq)
		t.mu.Lock()
		buddy := t.buddyPeerTCP
		onBuddy := t.onBuddyCallback
		t.mu.Unlock()
		requester := protocol.EndpointFromInet(&net.TCPAddr{IP: addr.IP, Port: int(req.TCPPort)})
		if onBuddy != nil && buddy != nil && req.TCPPort > 0 {
			onBuddy(buddy, req.Check, req.File, requester)
		} else if t.onCallback != nil && req.TCPPort > 0 && addr != nil {
			// No buddy relationship yet: keep the legacy behaviour of offering
			// the requester as a source so the transfer can still progress.
			t.onCallback(protocol.EndpointFromInet(&net.TCPAddr{IP: addr.IP, Port: int(req.TCPPort)}))
		}
		logx.Debug("kad callback request", "from", addr.String(), "peerTCP", req.TCPPort, "buddy", buddyString(buddy))
	}
}

func (t *DHTTracker) handleBootstrapResponse(addr *net.UDPAddr, res kadproto.BootstrapRes) {
	t.mu.Lock()
	node := t.addOrUpdateNodeLocked(res.ID, addr, res.TCPPort, res.Version, false)
	t.confirmNodeLocked(node)
	for _, contact := range res.Contacts {
		contactNode := t.addOrUpdateNodeLocked(contact.ID, udpAddrFromKad(contact.Endpoint), contact.Endpoint.TCPPort, contact.Version, false)
		t.maybeSendHelloLocked(contactNode)
	}
	t.mu.Unlock()
}

func (t *DHTTracker) handleFindResponse(addr *net.UDPAddr, res kadproto.Res) {
	t.mu.Lock()
	for _, entry := range res.Results {
		entryNode := t.addOrUpdateNodeLocked(entry.ID, udpAddrFromKad(entry.Endpoint), entry.Endpoint.TCPPort, entry.Version, false)
		t.maybeSendHelloLocked(entryNode)
	}
	if node := t.nodes[addr.String()]; node != nil {
		node.LastSeen = time.Now()
		t.confirmNodeLocked(node)
	}
	t.mu.Unlock()
}

func (t *DHTTracker) handleHello(addr *net.UDPAddr, hello kadproto.Hello, reply bool) {
	t.mu.Lock()
	node := t.addOrUpdateNodeLocked(hello.ID, addr, hello.TCPPort, hello.Version, false)
	if node != nil {
		node.HelloSent = true
		t.confirmNodeLocked(node)
	}
	t.mu.Unlock()
	if reply {
		t.writePacket(addr, kadproto.Hello{
			ID:      t.selfID,
			TCPPort: uint16(t.listenPort), // called with t.mu held; never re-enter ListenPort()
			Version: kadproto.KademliaVersion,
		}, kadproto.HelloResOp)
	}
}

func (t *DHTTracker) handleBootstrapRequest(addr *net.UDPAddr) {
	t.mu.Lock()
	contacts := t.closestEntriesLocked(t.selfID, 20)
	t.mu.Unlock()
	_, _ = t.writePacketWithOpcode(addr, kadproto.BootstrapRes{
		ID:       t.selfID,
		TCPPort:  uint16(t.ListenPort()),
		Version:  kadproto.KademliaVersion,
		Contacts: contacts,
	})
}

func (t *DHTTracker) handleFindRequest(addr *net.UDPAddr, req kadproto.Req) {
	t.mu.Lock()
	contacts := t.closestEntriesLocked(req.Target, 20)
	t.mu.Unlock()
	_, _ = t.writePacketWithOpcode(addr, kadproto.Res{
		Target:  req.Target,
		Results: contacts,
	})
}

func (t *DHTTracker) handleSearchSourcesRequest(addr *net.UDPAddr, req kadproto.SearchSourcesReq) {
	t.mu.Lock()
	results := t.searchEntriesLocked(req.Target.Hash)
	t.mu.Unlock()
	if len(results) == 0 {
		return
	}
	t.sendSearchResults(addr, req.Target, results)
}

func (t *DHTTracker) handleSearchKeysRequest(addr *net.UDPAddr, req kadproto.SearchKeysReq) {
	t.mu.Lock()
	results := t.keywordEntriesLocked(req.Target.Hash)
	t.mu.Unlock()
	if len(results) == 0 {
		return
	}
	t.sendSearchResults(addr, req.Target, results)
}

func (t *DHTTracker) handlePublishSourcesRequest(addr *net.UDPAddr, req kadproto.PublishSourcesReq) {
	t.mu.Lock()
	if addr != nil {
		t.addSourceIPLocked(&req.Source, addr)
	}
	t.storeSourceLocked(req.FileID.Hash, req.Source)
	t.mu.Unlock()
	if addr != nil && t.storagePoint != nil {
		_, _ = t.writePacket(t.storagePoint, req)
	}
	_, _ = t.writePacket(addr, kadproto.PublishRes{
		FileID: req.FileID,
		Count:  1,
	})
}

func (t *DHTTracker) handlePublishKeysRequest(addr *net.UDPAddr, req kadproto.PublishKeysReq) {
	t.mu.Lock()
	for i, source := range req.Sources {
		if addr != nil {
			t.addSourceIPLocked(&source, addr)
			req.Sources[i] = source
		}
		t.storeKeywordLocked(req.KeywordID.Hash, source)
	}
	t.mu.Unlock()
	if addr != nil && t.storagePoint != nil {
		_, _ = t.writePacket(t.storagePoint, req)
	}
	_, _ = t.writePacket(addr, kadproto.PublishRes{
		FileID: req.KeywordID,
		Count:  1,
	})
}

func (t *DHTTracker) handlePublishNotesRequest(addr *net.UDPAddr, req kadproto.PublishNotesReq) {
	t.mu.Lock()
	for i, note := range req.Notes {
		if addr != nil {
			t.addSourceIPLocked(&note, addr)
			req.Notes[i] = note
		}
		t.storeNotesLocked(req.FileID.Hash, note)
	}
	t.mu.Unlock()
	if addr != nil && t.storagePoint != nil {
		_, _ = t.writePacket(t.storagePoint, req)
	}
	_, _ = t.writePacket(addr, kadproto.PublishNotesRes{
		PublishRes: kadproto.PublishRes{
			FileID: req.FileID,
			Count:  1,
		},
	})
}

func (t *DHTTracker) handleFirewalledRequest(addr *net.UDPAddr, req kadproto.FirewalledReq) {
	_ = req
	_, _ = t.writePacket(addr, kadproto.FirewalledRes{
		IP: protocolIP(addr.IP),
	})
}

// firewalledFromExternalIPsLocked interprets the two external IPs reported by
// independent KAD nodes. A wildcard UDP bind (0.0.0.0) is normal for eMule
// clients behind NAT, so comparing the reported IPs to the bind address would
// mark every such client firewalled. In that case require two non-zero, equal
// reports instead.
func (t *DHTTracker) firewalledFromExternalIPsLocked() bool {
	if t == nil || len(t.externalIPs) < 2 {
		return true
	}
	first, second := t.externalIPs[0], t.externalIPs[1]
	if first == 0 || second == 0 {
		return true
	}
	localIP := uint32(0)
	if t.conn != nil {
		if udpAddr, ok := t.conn.LocalAddr().(*net.UDPAddr); ok {
			localIP = protocolIP(udpAddr.IP)
		}
	}
	if localIP == 0 {
		return first != second
	}
	return first != localIP || second != localIP
}

func (t *DHTTracker) handleFirewalledResponse(addr *net.UDPAddr, res kadproto.FirewalledRes) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if node := t.nodes[addr.String()]; node != nil {
		t.confirmNodeLocked(node)
	}
	if res.IP != 0 && len(t.externalIPs) < 2 {
		t.externalIPs = append(t.externalIPs, res.IP)
	}
	if len(t.externalIPs) >= 2 {
		t.firewalled = t.firewalledFromExternalIPsLocked()
		t.externalIPs = t.externalIPs[:0]
	}
}

func (t *DHTTracker) handleSearchNotesRequest(addr *net.UDPAddr, req kadproto.SearchNotesReq) {
	t.mu.Lock()
	results := t.notesEntriesLocked(req.Target.Hash)
	t.mu.Unlock()
	if len(results) == 0 {
		return
	}
	t.sendSearchResults(addr, req.Target, results)
}

func (t *DHTTracker) maybeSendHelloLocked(node *KadRoutingNode) {
	if node == nil || node.Addr == nil || node.HelloSent {
		return
	}
	node.HelloSent = true
	t.writePacketLocked(node.Addr, kadproto.Hello{
		ID:      t.selfID,
		TCPPort: uint16(t.listenPort), // called with t.mu held; never re-enter ListenPort()
		Version: kadproto.KademliaVersion,
	}, kadproto.HelloReqOp)
	t.rpc.Invoke(&kadRPCTransaction{endpointKey: node.Addr.String(), opcode: kadproto.HelloResOp})
}

func (t *DHTTracker) knownNodesLocked(requireID bool) []*KadRoutingNode {
	nodes := make([]*KadRoutingNode, 0, len(t.nodes))
	for _, node := range t.nodes {
		if node == nil || node.Addr == nil {
			continue
		}
		if requireID && !node.KnownID() {
			continue
		}
		nodes = append(nodes, node)
	}
	return nodes
}

func (t *DHTTracker) PublishSource(hash protocol.Hash, endpoint protocol.Endpoint, size int64) bool {
	if !endpoint.Defined() {
		return false
	}
	if err := t.Start(); err != nil {
		return false
	}
	entry := kadproto.SearchEntry{
		ID: kadproto.NewID(hash),
		Tags: []kadproto.Tag{
			{Type: kadproto.TagTypeUint8, ID: kadproto.TagSourceType, UInt64: 1},
			{Type: kadproto.TagTypeUint32, ID: kadproto.TagSourceIP, UInt64: uint64(protocolIPToKadTag(endpoint.IP()))},
			{Type: kadproto.TagTypeUint16, ID: kadproto.TagSourcePort, UInt64: uint64(uint16(endpoint.Port()))},
		},
	}
	if size > 0 {
		entry.Tags = append(entry.Tags, kadproto.Tag{Type: kadproto.TagTypeUint64, ID: 0xD3, UInt64: uint64(size)})
	}
	t.mu.Lock()
	t.storeSourceLocked(hash, entry)
	nodes := t.closestNodesLocked(kadproto.NewID(hash), 5, true)
	t.mu.Unlock()
	if len(nodes) == 0 {
		return false
	}
	req := kadproto.PublishSourcesReq{FileID: kadproto.NewID(hash), Source: entry}
	for _, node := range nodes {
		if node == nil || node.Addr == nil {
			continue
		}
		_, _ = t.writePacket(node.Addr, req)
	}
	return true
}

func (t *DHTTracker) PublishKeyword(keywordHash protocol.Hash, entries ...kadproto.SearchEntry) bool {
	if len(entries) == 0 {
		return false
	}
	if err := t.Start(); err != nil {
		return false
	}
	t.mu.Lock()
	for _, entry := range entries {
		t.storeKeywordLocked(keywordHash, entry)
	}
	nodes := t.closestNodesLocked(kadproto.NewID(keywordHash), 5, true)
	t.mu.Unlock()
	if len(nodes) == 0 {
		return false
	}
	req := kadproto.PublishKeysReq{KeywordID: kadproto.NewID(keywordHash), Sources: entries}
	for _, node := range nodes {
		if node == nil || node.Addr == nil {
			continue
		}
		_, _ = t.writePacket(node.Addr, req)
	}
	return true
}

func (t *DHTTracker) PublishNotes(fileHash protocol.Hash, entries ...kadproto.SearchEntry) bool {
	if len(entries) == 0 {
		return false
	}
	if err := t.Start(); err != nil {
		return false
	}
	t.mu.Lock()
	for _, entry := range entries {
		t.storeNotesLocked(fileHash, entry)
	}
	nodes := t.closestNodesLocked(kadproto.NewID(fileHash), 5, true)
	t.mu.Unlock()
	if len(nodes) == 0 {
		return false
	}
	req := kadproto.PublishNotesReq{FileID: kadproto.NewID(fileHash), Notes: entries}
	for _, node := range nodes {
		if node == nil || node.Addr == nil {
			continue
		}
		_, _ = t.writePacket(node.Addr, req)
	}
	return true
}

func (t *DHTTracker) SearchKeywords(hash protocol.Hash, cb func([]kadproto.SearchEntry)) bool {
	return t.SearchKeywordsWithProgress(hash, cb, nil)
}

// SearchKeywordsWithProgress is the streaming variant used by the keyword
// search API: progress receives every SEARCH_RES batch as it arrives, while cb
// still fires once when the traversal is complete.
func (t *DHTTracker) SearchKeywordsWithProgress(hash protocol.Hash, cb func([]kadproto.SearchEntry), progress func([]kadproto.SearchEntry)) bool {
	if cb == nil {
		return false
	}
	if err := t.Start(); err != nil {
		return false
	}
	t.mu.Lock()
	if len(t.nodes) == 0 && len(t.table.RouterNodes()) == 0 {
		t.mu.Unlock()
		return false
	}
	t.mu.Unlock()
	return t.node.searchKeywords(hash, cb, progress)
}

func (t *DHTTracker) SetStoragePoint(addr *net.UDPAddr) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.storagePoint = normalizeUDPAddr(addr)
}

func (t *DHTTracker) IsFirewalled() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.firewalled
}

func (t *DHTTracker) ListenPort() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.listenPort
}

func (t *DHTTracker) setListenPort(port int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.listenPort = port
}

func (t *DHTTracker) Status() DHTStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	live, replacements := t.table.Size()
	// Pinged is only set by confirmNodeLocked after a real UDP reply. Counting
	// routing-table entries as "bootstrapped" hides the case where nodes.dat
	// was loaded but no peer ever answered (e.g. incompatible Kad2 crypto).
	verified := 0
	for _, node := range t.nodes {
		if node != nil && node.Responded && node.KnownID() {
			verified++
		}
	}
	status := DHTStatus{
		Firewalled:       t.firewalled,
		LiveNodes:        live,
		ReplacementNodes: replacements,
		RouterNodes:      len(t.table.RouterNodes()),
		KnownNodes:       len(t.nodes),
		VerifiedNodes:    verified,
		ListenPort:       t.listenPort,
	}
	if t.node != nil {
		status.RunningTraversals = len(t.node.running)
		status.InitialBootstrap = t.node.initialBootstrapRequired
	}
	status.Bootstrapped = verified > 0
	if t.storagePoint != nil {
		status.StoragePoint = t.storagePoint.String()
	}
	return status
}

func (t *DHTTracker) SnapshotState() *ClientDHTState {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := &ClientDHTState{
		SelfID:              t.selfID.Hash,
		Firewalled:          t.firewalled,
		LastBootstrap:       timeToMillis(t.lastBootstrap),
		LastRefresh:         timeToMillis(t.lastRefresh),
		LastFirewalledCheck: timeToMillis(t.lastFirewalledCheck),
		Nodes:               make([]ClientDHTNodeState, 0, len(t.nodes)),
		RouterNodes:         make([]string, 0, len(t.table.RouterNodes())),
	}
	if t.storagePoint != nil {
		state.StoragePoint = t.storagePoint.String()
	}
	for _, addr := range t.table.RouterNodes() {
		if addr != nil {
			state.RouterNodes = append(state.RouterNodes, addr.String())
		}
	}
	for _, node := range t.nodes {
		if node == nil || node.Addr == nil {
			continue
		}
		state.Nodes = append(state.Nodes, ClientDHTNodeState{
			ID:        node.ID.Hash,
			Addr:      node.Addr.String(),
			TCPPort:   node.TCPPort,
			Version:   node.Version,
			Seed:      node.Seed,
			HelloSent: node.HelloSent,
			Pinged:    node.Pinged,
			Responded: node.Responded,
			FailCount: node.FailCount,
			FirstSeen: timeToMillis(node.FirstSeen),
			LastSeen:  timeToMillis(node.LastSeen),
		})
	}
	return state
}

func (t *DHTTracker) ApplyState(state *ClientDHTState) error {
	if state == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !state.SelfID.Equal(protocol.Invalid) {
		t.selfID = kadproto.NewID(state.SelfID)
	}
	t.table = newKadRoutingTable(t.selfID, 10)
	t.nodes = make(map[string]*KadRoutingNode, len(state.Nodes))
	t.firewalled = state.Firewalled
	t.lastBootstrap = millisToTime(state.LastBootstrap)
	t.lastRefresh = millisToTime(state.LastRefresh)
	t.lastFirewalledCheck = millisToTime(state.LastFirewalledCheck)
	t.table.lastBootstrap = t.lastBootstrap
	t.table.lastRefresh = t.lastRefresh
	t.storagePoint = nil
	if state.StoragePoint != "" {
		if addr, err := net.ResolveUDPAddr("udp", state.StoragePoint); err == nil {
			t.storagePoint = normalizeUDPAddr(addr)
		}
	}
	for _, router := range state.RouterNodes {
		addr, err := net.ResolveUDPAddr("udp", router)
		if err != nil {
			continue
		}
		t.table.AddRouterNode(addr)
	}
	for _, record := range state.Nodes {
		addr, err := net.ResolveUDPAddr("udp", record.Addr)
		if err != nil {
			continue
		}
		node := &KadRoutingNode{
			ID:        kadproto.NewID(record.ID),
			Addr:      normalizeUDPAddr(addr),
			TCPPort:   record.TCPPort,
			Version:   record.Version,
			Seed:      record.Seed,
			HelloSent: record.HelloSent,
			Pinged:    record.Pinged,
			Responded: record.Responded,
			FailCount: record.FailCount,
			FirstSeen: millisToTime(record.FirstSeen),
			LastSeen:  millisToTime(record.LastSeen),
		}
		t.nodes[node.Addr.String()] = node
		if node.Pinged {
			t.table.NodeSeen(node)
		} else {
			t.table.HeardAbout(node)
		}
	}
	if t.node != nil {
		live, _ := t.table.Size()
		t.node.initialBootstrapRequired = live == 0
	}
	return nil
}

func (t *DHTTracker) closestNodesLocked(target kadproto.ID, limit int, requireID bool) []*KadRoutingNode {
	var nodes []*KadRoutingNode
	if requireID {
		nodes = t.table.FindClosest(target, limit, true)
	} else {
		nodes = t.knownNodesLocked(false)
	}
	if len(nodes) == 0 {
		return nil
	}
	if !requireID {
		sortKadNodesByDistance(nodes, target)
	}
	if limit > 0 && len(nodes) > limit {
		nodes = nodes[:limit]
	}
	return nodes
}

func (t *DHTTracker) closestEntriesLocked(target kadproto.ID, limit int) []kadproto.Entry {
	nodes := t.closestNodesLocked(target, limit, true)
	res := make([]kadproto.Entry, 0, len(nodes))
	for _, node := range nodes {
		if node == nil || node.Addr == nil {
			continue
		}
		res = append(res, kadproto.Entry{
			ID: node.ID,
			Endpoint: kadproto.Endpoint{
				IP:      protocolIP(node.Addr.IP),
				UDPPort: uint16(node.Addr.Port),
				TCPPort: node.TCPPort,
			},
			Version: node.Version,
		})
	}
	return res
}

func (t *DHTTracker) addOrUpdateNode(id kadproto.ID, addr *net.UDPAddr, tcpPort uint16, version byte, seed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.addOrUpdateNodeLocked(id, addr, tcpPort, version, seed)
}

// rememberUDPKey stores the sender verify key advertised by a Kad2 peer.
// It does not mark the node alive: only an application-level reply does that.
func (t *DHTTracker) rememberUDPKey(addr *net.UDPAddr, key uint32) {
	if addr == nil || key == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	node := t.nodes[addr.String()]
	if node == nil {
		node = &KadRoutingNode{Addr: normalizeUDPAddr(addr)}
		t.nodes[node.Key()] = node
	}
	node.UDPKey = key
}

func (t *DHTTracker) addOrUpdateNodeLocked(id kadproto.ID, addr *net.UDPAddr, tcpPort uint16, version byte, seed bool) *KadRoutingNode {
	addr = normalizeUDPAddr(addr)
	if addr == nil {
		return nil
	}
	key := addr.String()
	node := t.nodes[key]
	if node == nil {
		node = &KadRoutingNode{Addr: addr}
		t.nodes[key] = node
	}
	node.Addr = addr
	if !id.Hash.Equal(protocol.Invalid) {
		node.ID = id
	}
	if tcpPort != 0 {
		node.TCPPort = tcpPort
	}
	if version != 0 {
		node.Version = version
	}
	node.Seed = node.Seed || seed
	node.LastSeen = time.Now()
	if node.FirstSeen.IsZero() {
		node.FirstSeen = node.LastSeen
	}
	if node.KnownID() {
		t.table.HeardAbout(node)
	}
	return node
}

func (t *DHTTracker) storeSourceLocked(hash protocol.Hash, entry kadproto.SearchEntry) {
	key := hash.String()
	bucket := t.sourceIndex[key]
	if bucket == nil {
		bucket = make(map[string]kadproto.SearchEntry)
		t.sourceIndex[key] = bucket
	}
	entryKey := entry.ID.Hash.String()
	if endpoint, ok := entry.SourceEndpoint(); ok && endpoint.Defined() {
		entryKey = endpoint.String()
	}
	bucket[entryKey] = entry
}

func (t *DHTTracker) storeKeywordLocked(hash protocol.Hash, entry kadproto.SearchEntry) {
	key := hash.String()
	bucket := t.keywordIndex[key]
	if bucket == nil {
		bucket = make(map[string]kadproto.SearchEntry)
		t.keywordIndex[key] = bucket
	}
	entryKey := entry.ID.Hash.String()
	if name, ok := entry.StringTag(0x01); ok && name != "" {
		entryKey = entryKey + ":" + name
	}
	bucket[entryKey] = entry
}

func (t *DHTTracker) storeNotesLocked(hash protocol.Hash, entry kadproto.SearchEntry) {
	key := hash.String()
	bucket := t.notesIndex[key]
	if bucket == nil {
		bucket = make(map[string]kadproto.SearchEntry)
		t.notesIndex[key] = bucket
	}
	entryKey := entry.ID.Hash.String()
	if endpoint, ok := entry.SourceEndpoint(); ok && endpoint.Defined() {
		entryKey = endpoint.String()
	}
	bucket[entryKey] = entry
}

func (t *DHTTracker) searchEntriesLocked(hash protocol.Hash) []kadproto.SearchEntry {
	bucket := t.sourceIndex[hash.String()]
	if len(bucket) == 0 {
		return nil
	}
	results := make([]kadproto.SearchEntry, 0, len(bucket))
	for _, entry := range bucket {
		results = append(results, entry)
	}
	return results
}

func (t *DHTTracker) keywordEntriesLocked(hash protocol.Hash) []kadproto.SearchEntry {
	bucket := t.keywordIndex[hash.String()]
	if len(bucket) == 0 {
		return nil
	}
	results := make([]kadproto.SearchEntry, 0, len(bucket))
	for _, entry := range bucket {
		results = append(results, entry)
	}
	return results
}

func (t *DHTTracker) notesEntriesLocked(hash protocol.Hash) []kadproto.SearchEntry {
	bucket := t.notesIndex[hash.String()]
	if len(bucket) == 0 {
		return nil
	}
	results := make([]kadproto.SearchEntry, 0, len(bucket))
	for _, entry := range bucket {
		results = append(results, entry)
	}
	return results
}

func (t *DHTTracker) writePacket(addr *net.UDPAddr, packet any, extra ...byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.writePacketWithOpcodeLocked(addr, packet, extra...)
}

func (t *DHTTracker) writePacketLocked(addr *net.UDPAddr, packet any, extra ...byte) {
	_, _ = t.writePacketWithOpcodeLocked(addr, packet, extra...)
}

func (t *DHTTracker) writePacketWithOpcode(addr *net.UDPAddr, packet any, extra ...byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.writePacketWithOpcodeLocked(addr, packet, extra...)
}

func (t *DHTTracker) writePacketWithOpcodeLocked(addr *net.UDPAddr, packet any, extra ...byte) (int, error) {
	if t.conn == nil || addr == nil {
		return 0, errors.New("dht tracker socket is not ready")
	}
	raw, err := t.combiner.Pack(packet, extra...)
	if err != nil {
		return 0, err
	}
	opcode := byte(0)
	if len(raw) >= 2 {
		opcode = raw[1]
	}
	encrypted := false
	// Kad2 contacts require obfuscated UDP. Encrypt with the peer's KadID when
	// known, otherwise with the verify key it advertised in an earlier packet.
	if node := t.nodes[addr.String()]; node != nil && node.Version >= 6 {
		if wire, err := kadproto.EncryptDatagram(raw, node.ID, node.UDPKey, t.udpVerifyKey); err == nil {
			raw = wire
			encrypted = true
		} else {
			logx.Debug("kad udp encrypt failed", "to", addr.String(), "err", err.Error())
		}
	}
	n, writeErr := t.conn.WriteToUDP(raw, addr)
	logx.Debug("kad udp send", "to", addr.String(), "opcode", opcode,
		"bytes", len(raw), "encrypted", encrypted, "err", errorString(writeErr))
	return n, writeErr
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (t *DHTTracker) confirmNodeLocked(node *KadRoutingNode) {
	if node == nil || !node.KnownID() {
		return
	}
	node.Pinged = true
	node.Responded = true
	node.FailCount = 0
	node.LastSeen = time.Now()
	t.table.NodeSeen(node)
}

func errorsIsClosed(err error) bool {
	return err != nil && strings.Contains(err.Error(), "closed network connection")
}

func normalizeUDPAddr(addr *net.UDPAddr) *net.UDPAddr {
	if addr == nil {
		return nil
	}
	ip4 := addr.IP.To4()
	if ip4 == nil {
		return addr
	}
	return &net.UDPAddr{IP: ip4, Port: addr.Port}
}

func udpAddrFromKad(endpoint kadproto.Endpoint) *net.UDPAddr {
	// Endpoint.IP is stored the same way eMule/aMule write it: little-endian
	// on the wire, but held here as a numeric uint32 whose big-endian bytes
	// are the dotted IPv4 address. e.g. 0x4F751317 means 79.117.19.23.
	ip := net.IPv4(byte(endpoint.IP>>24), byte(endpoint.IP>>16), byte(endpoint.IP>>8), byte(endpoint.IP))
	return &net.UDPAddr{IP: ip, Port: int(endpoint.UDPPort)}
}

func protocolIP(ip net.IP) uint32 {
	ip4 := ip.To4()
	if len(ip4) != 4 {
		return 0
	}
	return uint32(ip4[0])<<24 | uint32(ip4[1])<<16 | uint32(ip4[2])<<8 | uint32(ip4[3])
}

// protocolIPToKadTag converts an internal eD2k endpoint IP (host order, e.g.
// 0x04030201 for 1.2.3.4) to the network-order uint32 expected in KAD
// TAG_SOURCEIP (0x01020304).
func protocolIPToKadTag(ip int32) uint32 {
	v := uint32(ip)
	return (v&0xff)<<24 | ((v>>8)&0xff)<<16 | ((v>>16)&0xff)<<8 | (v>>24)&0xff
}

func timeToMillis(value time.Time) int64 {
	if value.IsZero() {
		return 0
	}
	return value.UnixMilli()
}

func millisToTime(value int64) time.Time {
	if value <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(value)
}

func (t *DHTTracker) sendSearchResults(addr *net.UDPAddr, target kadproto.ID, results []kadproto.SearchEntry) {
	if addr == nil || len(results) == 0 {
		return
	}
	const maxEntriesPerPacket = 50
	const outputLimit = 8128
	packet := kadproto.SearchRes{Source: t.selfID, Target: target, Results: make([]kadproto.SearchEntry, 0, maxEntriesPerPacket)}
	bytesAllocated := 0
	for _, entry := range results {
		entrySize := kadSearchEntrySize(entry)
		if len(packet.Results) >= maxEntriesPerPacket || bytesAllocated+entrySize+32 > outputLimit {
			_, _ = t.writePacket(addr, packet)
			packet = kadproto.SearchRes{Source: t.selfID, Target: target, Results: make([]kadproto.SearchEntry, 0, maxEntriesPerPacket)}
			bytesAllocated = 0
		}
		packet.Results = append(packet.Results, entry)
		bytesAllocated += entrySize
	}
	if len(packet.Results) > 0 {
		_, _ = t.writePacket(addr, packet)
	}
}

func kadSearchEntrySize(entry kadproto.SearchEntry) int {
	size := 16 + 1
	for _, tag := range entry.Tags {
		size += 2
		switch tag.Type {
		case kadproto.TagTypeUint8:
			size++
		case kadproto.TagTypeUint16:
			size += 2
		case kadproto.TagTypeUint32:
			size += 4
		case kadproto.TagTypeUint64:
			size += 8
		case kadproto.TagTypeString:
			size += 2 + len(tag.String)
		default:
			if tag.Type >= kadproto.TagTypeStr1 && tag.Type <= kadproto.TagTypeStr1+15 {
				size += len(tag.String)
			}
		}
	}
	return size
}

func (t *DHTTracker) addSourceIPLocked(entry *kadproto.SearchEntry, addr *net.UDPAddr) {
	if entry == nil || addr == nil {
		return
	}
	for _, tag := range entry.Tags {
		if tag.ID == kadproto.TagSourceIP {
			return
		}
	}
	entry.Tags = append([]kadproto.Tag{{Type: kadproto.TagTypeUint32, ID: kadproto.TagSourceIP, UInt64: uint64(protocolIP(addr.IP))}}, entry.Tags...)
}

// buddyString renders a buddy TCP address for the debug log.
func buddyString(addr *net.TCPAddr) string {
	if addr == nil {
		return "none"
	}
	return addr.String()
}

// requestLowIDCallbacks implements the FINDSOURCE branch of eMule's
// CSearch::ProcessResponse: for every firewalled source in a search answer, a
// KADEMLIA_CALLBACK_REQ goes to the contact that returned it, carrying our TCP
// port so the buddy can relay it with OP_CALLBACK. The check field is the
// search target (the file's Kad ID), exactly as eMule writes m_uTarget.
func (t *DHTTracker) requestLowIDCallbacks(buddy *net.UDPAddr, target protocol.Hash, results []kadproto.SearchEntry) {
	if t == nil || buddy == nil {
		return
	}
	t.mu.Lock()
	port := t.buddyTCPPort
	t.mu.Unlock()
	if port <= 0 {
		return
	}
	for _, entry := range results {
		source, ok := entry.SourceEndpoint()
		if !ok || source.Port() <= 0 || !IsLowID(source.IP()) {
			continue
		}
		file := entry.ID.Hash
		key := buddy.String() + "|" + file.String()
		t.mu.Lock()
		if t.callbackSent == nil {
			t.callbackSent = make(map[string]struct{})
		}
		if _, seen := t.callbackSent[key]; seen {
			t.mu.Unlock()
			continue
		}
		t.callbackSent[key] = struct{}{}
		t.mu.Unlock()

		var check, fileID [16]byte
		copy(check[:], target.Bytes())
		copy(fileID[:], file.Bytes())
		packet := kadproto.CallbackReq{Check: check, File: fileID, TCPPort: uint16(port)}
		if _, err := t.writePacket(buddy, packet); err != nil {
			logx.Debug("kad callback request failed", "buddy", buddy.String(), "file", file.String(), "err", err.Error())
		}
	}
}
