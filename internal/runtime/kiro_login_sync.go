package runtime

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// A Kiro CLI copy of the login (copyKiroLogin) holds whatever access token
// the machine's login had at copy time. When the machine's login has no
// refresh token, for example one an external account manager writes and
// renews every 25 minutes, the copy cannot refresh itself and the run dies
// once that token expires, at most about an hour in (#122). The sync below
// keeps every copy made by this process on the machine's current token:
// kiro-cli re-reads its database when it refreshes, so a running process
// picks up a replaced file (verified against kiro-cli 3.14.0).

// kiroLoginSyncInterval is how often copies are compared with the machine's
// login. kiro-cli starts refreshing about three minutes before expiry.
var kiroLoginSyncInterval = 30 * time.Second

// kiroLoginSyncTTL drops a copy no run has registered again for this long.
const kiroLoginSyncTTL = 12 * time.Hour

type kiroLoginCopy struct {
	home     AgentCLIHome
	rel      string
	written  string // expires_at of the token last written into the copy
	lastSeen time.Time
}

var kiroLoginCopies = struct {
	sync.Mutex
	items map[string]*kiroLoginCopy
	once  sync.Once
}{items: map[string]*kiroLoginCopy{}}

// registerKiroLoginCopy keeps the copy at rel in home on the machine's
// current login until no run has used it for kiroLoginSyncTTL.
func registerKiroLoginCopy(home AgentCLIHome, rel, written string) {
	kiroLoginCopies.Lock()
	key := filepath.Join(home.Path(), rel)
	kiroLoginCopies.items[key] = &kiroLoginCopy{home: home, rel: rel, written: written, lastSeen: time.Now()}
	kiroLoginCopies.Unlock()
	kiroLoginCopies.once.Do(func() {
		go func() {
			for range time.Tick(kiroLoginSyncInterval) {
				syncKiroLoginCopies()
			}
		}()
	})
}

// syncKiroLoginCopies writes the machine's login into every registered copy
// whose token is older. A copy is only replaced, never read: it lives where
// sandboxed agents can write.
func syncKiroLoginCopies() {
	source := kiroLoginDatabase()
	if source == "" || !KiroLoginAvailable() {
		return
	}
	current, err := kiroLoginExpiry(source)
	if err != nil || current == "" {
		return
	}
	kiroLoginCopies.Lock()
	defer kiroLoginCopies.Unlock()
	var data []byte
	for key, c := range kiroLoginCopies.items {
		if time.Since(c.lastSeen) > kiroLoginSyncTTL {
			delete(kiroLoginCopies.items, key)
			continue
		}
		// RFC 3339 times with the same layout compare as strings.
		if current <= c.written {
			continue
		}
		if data == nil {
			if data, err = kiroLoginSnapshot(source); err != nil {
				log.Printf("kiro login sync: %v", err)
				return
			}
		}
		if err := replaceAgentCLIFile(c.home, c.rel, data); err != nil {
			// The run is over and its workspace gone, or the sandbox
			// replaced the directory: stop following this copy.
			if !os.IsNotExist(err) {
				log.Printf("kiro login sync %s: %v", key, err)
			}
			delete(kiroLoginCopies.items, key)
			continue
		}
		c.written = current
	}
}

// kiroLoginExpiry is expires_at of the access token in a kiro-cli database
// this process trusts (the machine's own), "" without a token.
func kiroLoginExpiry(path string) (string, error) {
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}).String())
	if err != nil {
		return "", err
	}
	defer db.Close()
	var raw string
	if err := db.QueryRow(`SELECT value FROM auth_kv WHERE key = 'kirocli:odic:token'`).Scan(&raw); err != nil {
		if err == sql.ErrNoRows {
			return "", nil
		}
		return "", err
	}
	var token struct {
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal([]byte(raw), &token); err != nil {
		return "", err
	}
	return token.ExpiresAt, nil
}

// replaceAgentCLIFile atomically replaces rel in home with data: a new file
// created next to it and renamed over it, both inside the home's os.Root,
// so a symlink a sandboxed agent planted is replaced, never followed. The
// directory must exist already: a run that is over is not recreated.
func replaceAgentCLIFile(home AgentCLIHome, rel string, data []byte) error {
	root, err := openAgentCLIHome(home)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := filepath.Dir(rel)
	if info, err := root.Lstat(dir); err != nil {
		return err
	} else if !info.IsDir() {
		return os.ErrNotExist
	}
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	tmp := filepath.Join(dir, ".loopforge-login-"+hex.EncodeToString(suffix))
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = root.Rename(tmp, rel)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}
