package fbhttp

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"strconv"
	"strings"
	"testing"
)

func driveKeyJSON(t *testing.T) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	b, _ := json.Marshal(map[string]string{
		"type": "service_account", "client_email": "fb@proj.iam.gserviceaccount.com", "private_key_id": "kid",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	return string(b)
}

func driveBody(t *testing.T, extra map[string]any) string {
	t.Helper()
	m := map[string]any{
		"name": "Team Drive", "kind": "gdrive", "driveRoot": "0AbCdEfGhIjKlMnOpQ",
		"serviceAccount": driveKeyJSON(t), "currentPassword": remotesTestPassword,
	}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func TestRemotesDriveTargets(t *testing.T) {
	cfg := enabledConfig(t)
	f := newRemotesFixture(t, cfg)

	// Drive off: refused, nothing stored.
	if code, obj, _ := f.do(f.admin, "POST", "/api/remotes", driveBody(t, nil)); code != 400 || !strings.Contains(obj["error"].(string), "FB_REMOTES_GDRIVE") {
		t.Fatalf("create with Drive disabled: %d %v", code, obj)
	}
	if _, obj, _ := f.do(f.admin, "GET", "/api/remotes/status", ""); obj["drive"] != false {
		t.Fatalf("status.drive = %v", obj["drive"])
	}

	cfg.Drive = true
	if _, obj, _ := f.do(f.admin, "GET", "/api/remotes/status", ""); obj["drive"] != true {
		t.Fatalf("status.drive = %v", obj["drive"])
	}
	// Non-admins never get in.
	if code, _, _ := f.do(f.user, "POST", "/api/remotes", driveBody(t, nil)); code != 403 {
		t.Fatalf("non-admin create: %d", code)
	}
	// A key with a missing/invalid credential is refused.
	if code, _, _ := f.do(f.admin, "POST", "/api/remotes", driveBody(t, map[string]any{"serviceAccount": `{"type":"authorized_user"}`})); code != 400 {
		t.Fatalf("bad key: %d", code)
	}
	// Re-auth is required.
	if code, _, _ := f.do(f.admin, "POST", "/api/remotes", driveBody(t, map[string]any{"currentPassword": "nope"})); code != 403 {
		t.Fatalf("reauth: %d", code)
	}

	code, obj, _ := f.do(f.admin, "POST", "/api/remotes", driveBody(t, map[string]any{"host": "10.0.0.1", "subject": "Ops@Example.com"}))
	if code != 200 {
		t.Fatalf("create: %d %v", code, obj)
	}
	if obj["kind"] != "gdrive" || obj["clientEmail"] != "fb@proj.iam.gserviceaccount.com" || obj["pinned"] != true ||
		obj["host"] != "" || obj["subject"] != "ops@example.com" || obj["authType"] != "serviceAccount" {
		t.Fatalf("view: %v", obj)
	}
	for _, k := range []string{"secretBox", "serviceAccount", "privateKey"} {
		if _, ok := obj[k]; ok {
			t.Fatalf("response leaks %s", k)
		}
	}
	id := strconv.Itoa(int(obj["id"].(float64)))

	// Host-key operations do not apply.
	if code, _, _ := f.do(f.admin, "POST", "/api/remotes/"+id+"/scan", ""); code != 400 {
		t.Fatalf("scan on Drive: %d", code)
	}
	// Kind is immutable; keeping the key on update works without resending it.
	if code, _, _ := f.do(f.admin, "PUT", "/api/remotes/"+id, `{"name":"x","kind":"sftp","host":"127.0.0.1","username":"u","authType":"password","password":"p","currentPassword":"`+remotesTestPassword+`"}`); code != 400 {
		t.Fatalf("kind change: %d", code)
	}
	code, obj, _ = f.do(f.admin, "PUT", "/api/remotes/"+id, `{"name":"Renamed","driveRoot":"0AbCdEfGhIjKlMnOpQ","basePath":"/sub","currentPassword":"`+remotesTestPassword+`"}`)
	if code != 200 || obj["name"] != "Renamed" || obj["basePath"] != "/sub" || obj["pinned"] != true {
		t.Fatalf("update keeping key: %d %v", code, obj)
	}
}
