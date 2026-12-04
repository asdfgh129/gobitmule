package goed2k

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/asdfgh129/gobitmule/internal/ed2k/data"
	"github.com/asdfgh129/gobitmule/internal/ed2k/disk"
	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

const clientStateVersion = 2

type ClientStateStore interface {
	Load() (*ClientState, error)
	Save(state *ClientState) error
}

type ClientState struct {
	Version       int                   `json:"version"`
	UserHash      protocol.Hash         `json:"user_hash,omitempty"`
	SecureIdent   bool                  `json:"secure_ident,omitempty"`
	ServerAddress string                `json:"server_address,omitempty"`
	Transfers     []ClientTransferState `json:"transfers"`
	Credits       []ClientCreditState   `json:"credits,omitempty"`
	FriendSlots   []protocol.Hash       `json:"friend_slots,omitempty"`
	DHT           *ClientDHTState       `json:"dht,omitempty"`
	// SecureIdentKey is the long term SecureIdent identity (eMule cryptkey.dat).
	// Without it every restart presents a new key and peers forget our credits.
	SecureIdentKey *ClientIdentKeyState `json:"secure_ident_key,omitempty"`
}

// ClientIdentKeyState is the 384 bit RSA identity in base64. It is not a
// secret in the eMule threat model (the public half is sent to every peer) but
// it must not be regenerated: the private half is what proves ownership of the
// user hash.
type ClientIdentKeyState struct {
	N string `json:"n"`
	D string `json:"d"`
	E int    `json:"e"`
}

type ClientTransferState struct {
	Hash       protocol.Hash                `json:"hash"`
	Size       int64                        `json:"size"`
	CreateTime int64                        `json:"create_time"`
	TargetPath string                       `json:"target_path"`
	Paused     bool                         `json:"paused"`
	UploadPrio UploadPriority               `json:"upload_prio,omitempty"`
	ResumeData *protocol.TransferResumeData `json:"resume_data,omitempty"`
}

type ClientDHTState struct {
	SelfID              protocol.Hash        `json:"self_id,omitempty"`
	Firewalled          bool                 `json:"firewalled"`
	LastBootstrap       int64                `json:"last_bootstrap,omitempty"`
	LastRefresh         int64                `json:"last_refresh,omitempty"`
	LastFirewalledCheck int64                `json:"last_firewalled_check,omitempty"`
	StoragePoint        string               `json:"storage_point,omitempty"`
	Nodes               []ClientDHTNodeState `json:"nodes,omitempty"`
	RouterNodes         []string             `json:"router_nodes,omitempty"`
}

type ClientDHTNodeState struct {
	ID        protocol.Hash `json:"id,omitempty"`
	Addr      string        `json:"addr"`
	TCPPort   uint16        `json:"tcp_port,omitempty"`
	Version   byte          `json:"version,omitempty"`
	Seed      bool          `json:"seed,omitempty"`
	HelloSent bool          `json:"hello_sent,omitempty"`
	Pinged    bool          `json:"pinged,omitempty"`
	Responded bool          `json:"responded,omitempty"`
	FailCount int           `json:"fail_count,omitempty"`
	FirstSeen int64         `json:"first_seen,omitempty"`
	LastSeen  int64         `json:"last_seen,omitempty"`
}

type FileClientStateStore struct {
	path string
}

func NewFileClientStateStore(path string) *FileClientStateStore {
	return &FileClientStateStore{path: path}
}

func (s *FileClientStateStore) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

func (s *FileClientStateStore) Load() (*ClientState, error) {
	if s == nil || s.path == "" {
		return nil, errors.New("state path is empty")
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return nil, err
	}
	var state ClientState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	if state.Version == 0 {
		state.Version = clientStateVersion
	}
	return &state, nil
}

func (s *FileClientStateStore) Save(state *ClientState) error {
	if s == nil || s.path == "" {
		return errors.New("state path is empty")
	}
	if state == nil {
		state = &ClientState{Version: clientStateVersion}
	}
	if state.Version == 0 {
		state.Version = clientStateVersion
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmpPath := s.path + ".tmp"
	if err := os.WriteFile(tmpPath, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (c *Client) SetStateStore(store ClientStateStore) {
	c.stateStore = store
}

func (c *Client) StateStore() ClientStateStore {
	return c.stateStore
}

func (c *Client) SetStatePath(path string) {
	if path == "" {
		c.stateStore = nil
		return
	}
	c.stateStore = NewFileClientStateStore(path)
}

func (c *Client) StatePath() string {
	fileStore, ok := c.stateStore.(*FileClientStateStore)
	if !ok || fileStore == nil {
		return ""
	}
	return fileStore.Path()
}

func (c *Client) SaveState(path string) error {
	if path != "" {
		c.SetStatePath(path)
	}
	if c.stateStore == nil {
		return errors.New("state store is not configured")
	}
	state, err := c.snapshotState()
	if err != nil {
		return err
	}
	return c.stateStore.Save(state)
}

func (c *Client) LoadState(path string) error {
	if path != "" {
		c.SetStatePath(path)
	}
	if c.stateStore == nil {
		return errors.New("state store is not configured")
	}
	state, err := c.stateStore.Load()
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return c.applyState(state)
}

func (c *Client) snapshotState() (*ClientState, error) {
	handles := c.session.GetTransfers()
	sort.Slice(handles, func(i, j int) bool {
		return handles[i].GetHash().String() < handles[j].GetHash().String()
	})
	state := &ClientState{
		Version:       clientStateVersion,
		UserHash:      c.UserHash(),
		SecureIdent:   c.SecureIdent(),
		ServerAddress: c.serverAddr,
		Transfers:     make([]ClientTransferState, 0, len(handles)),
		Credits:       c.session.Credits().Snapshot(),
		FriendSlots:   c.session.friendSlotSnapshot(),
	}
	if n, d, e := c.session.IdentKeyMaterial(); len(n) > 0 && len(d) > 0 && e > 0 {
		state.SecureIdentKey = &ClientIdentKeyState{
			N: base64.StdEncoding.EncodeToString(n),
			D: base64.StdEncoding.EncodeToString(d),
			E: e,
		}
	}
	if tracker := c.GetDHTTracker(); tracker != nil {
		state.DHT = tracker.SnapshotState()
	}
	for _, handle := range handles {
		if !handle.IsValid() {
			continue
		}
		rd := handle.GetResumeData()
		if handle.transfer.IsAborted() && !hasResumableProgress(rd) {
			// An aborted transfer with nothing downloaded is a cancelled
			// task, not resumable work: persisting it would resurrect a
			// cancelled download on restart. Aborted transfers that DO carry
			// a bitmap are kept — Client.Stop() aborts every transfer on
			// process exit, and dropping them was the "reset to zero" bug.
			continue
		}
		path := handle.GetFilePath()
		if path == "" {
			continue
		}
		state.Transfers = append(state.Transfers, ClientTransferState{
			Hash:       handle.GetHash(),
			Size:       handle.GetSize(),
			CreateTime: handle.GetCreateTime(),
			TargetPath: path,
			Paused:     handle.IsPaused(),
			UploadPrio: handle.transfer.UploadPriority(),
			ResumeData: rd,
		})
	}
	return state, nil
}

// hasResumableProgress reports whether a resume snapshot contains bytes that
// would be lost if the record were dropped. Empty transfers are excluded so
// cancelling a task before it downloaded anything does not resurrect it, while
// graceful shutdown keeps every piece already written to the .part file.
func hasResumableProgress(rd *protocol.TransferResumeData) bool {
	if rd == nil {
		return false
	}
	if len(rd.DownloadedBlocks) > 0 {
		return true
	}
	// Pieces is a value type (protocol.BitField); its zero value has Len()==0.
	for i := 0; i < rd.Pieces.Len(); i++ {
		if rd.Pieces.GetBit(i) {
			return true
		}
	}
	return false
}

func (c *Client) applyState(state *ClientState) error {
	if state == nil {
		return nil
	}
	if state.Version != 0 && state.Version != 1 && state.Version != clientStateVersion {
		return errors.New("unsupported state version")
	}
	c.serverAddr = state.ServerAddress
	if !state.UserHash.Equal(protocol.Invalid) {
		if err := c.SetUserHash(state.UserHash); err != nil {
			return err
		}
	}
	if state.SecureIdent {
		c.SetSecureIdent(true)
	}
	if key := state.SecureIdentKey; key != nil {
		if n, errN := base64.StdEncoding.DecodeString(key.N); errN == nil {
			if d, errD := base64.StdEncoding.DecodeString(key.D); errD == nil {
				c.session.AdoptIdentKey(n, d, key.E)
			}
		}
	}
	c.session.Credits().ApplySnapshot(state.Credits)
	c.session.applyFriendSlotSnapshot(state.FriendSlots)
	if state.DHT != nil {
		if err := c.EnableDHT().ApplyState(state.DHT); err != nil {
			return err
		}
	}
	for _, record := range state.Transfers {
		if record.TargetPath == "" {
			continue
		}
		// Resume files written before the config layer expanded "~" carry a
		// literal "~/..." target. Recreating it would resurrect the bogus
		// directory under the daemon's CWD, so migrate it on load.
		targetPath := expandUserPath(record.TargetPath)
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			return err
		}
		atp := AddTransferParams{
			Hash:       record.Hash,
			CreateTime: record.CreateTime,
			Size:       record.Size,
			FilePath:   targetPath,
			Paused:     record.Paused,
			ResumeData: cloneResumeData(record.ResumeData),
			Handler:    disk.NewDesktopFileHandler(targetPath),
		}
		handle, err := c.session.AddTransferParams(atp)
		if err != nil {
			return err
		}
		if handle.IsValid() {
			handle.transfer.SetUploadPriority(record.UploadPrio)
		}
	}
	return nil
}

// expandUserPath expands a leading "~" in a persisted path. The engine has no
// config dependency on purpose (it is a standalone fork), so it carries the
// tiny bit of expansion it needs to migrate state written by older builds.
func expandUserPath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, strings.TrimPrefix(strings.TrimPrefix(p, "~"), "/"))
		}
	}
	return p
}

func cloneResumeData(src *protocol.TransferResumeData) *protocol.TransferResumeData {
	if src == nil {
		return nil
	}
	dst := &protocol.TransferResumeData{
		Hashes:           append([]protocol.Hash(nil), src.Hashes...),
		Pieces:           protocol.NewBitField(src.Pieces.Len()),
		DownloadedBlocks: append([]data.PieceBlock(nil), src.DownloadedBlocks...),
		Peers:            append([]protocol.Endpoint(nil), src.Peers...),
	}
	for i := 0; i < src.Pieces.Len(); i++ {
		if src.Pieces.GetBit(i) {
			dst.Pieces.SetBit(i)
		}
	}
	return dst
}

// ReadUserHashFromStateFile returns only the user hash stored in one client
// state file. An engine that starts before its state is loaded logs in to the
// server with a throwaway identity, which throws away every credit it earned:
// peers key upload-queue credit on the user hash. The adapter reads the hash
// this way so it can restore the identity before the first server login
// without also replaying the transfers it does not own.
func ReadUserHashFromStateFile(path string) (protocol.Hash, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return protocol.Invalid, err
	}
	var partial struct {
		UserHash protocol.Hash `json:"user_hash"`
	}
	if err := json.Unmarshal(raw, &partial); err != nil {
		return protocol.Invalid, err
	}
	return partial.UserHash, nil
}
