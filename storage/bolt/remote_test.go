package bolt

import (
	"path/filepath"
	"testing"

	"github.com/asdine/storm/v3"

	"github.com/filebrowser/filebrowser/v2/remote"
)

// Sealed credentials must survive a round trip through storm, whose JSON
// codec silently drops fields tagged json:"-".
func TestRemoteBackendPersistsSealedFields(t *testing.T) {
	db, err := storm.Open(filepath.Join(t.TempDir(), "fb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := remote.NewStorage(remoteBackend{db: db})
	tg := &remote.Target{Name: "b", Host: "10.0.0.1", Username: "u", AuthType: remote.AuthKey,
		SecretBox: []byte{1, 2, 3}, PassphraseBox: []byte{4}, HostKey: "SHA256:x"}
	if err := st.Save(tg); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(tg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.SecretBox) != "\x01\x02\x03" || string(got.PassphraseBox) != "\x04" || got.HostKey != "SHA256:x" {
		t.Fatalf("round trip lost data: %+v", got)
	}
	if err := st.Save(&remote.Target{Name: "b", Host: "h", Username: "u", AuthType: remote.AuthKey}); err == nil {
		t.Fatal("duplicate name accepted")
	}
}
