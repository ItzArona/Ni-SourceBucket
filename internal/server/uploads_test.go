package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"ni-sourcebucket/internal/security"
)

func decodeTicket(t *testing.T, body []byte) (ticketID, uploadPath string) {
	t.Helper()
	var response struct {
		Data struct {
			TicketID  string `json:"ticket_id"`
			UploadURL string `json:"upload_url"`
			Method    string `json:"method"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatal(err)
	}
	if response.Data.Method != "PUT" || response.Data.TicketID == "" || response.Data.UploadURL == "" {
		t.Fatalf("malformed ticket response: %s", body)
	}
	const prefix = "https://bucket.example"
	if !strings.HasPrefix(response.Data.UploadURL, prefix) {
		t.Fatalf("upload_url missing public origin: %s", response.Data.UploadURL)
	}
	return response.Data.TicketID, strings.TrimPrefix(response.Data.UploadURL, prefix)
}

// TestUploadTicketPublishesWithoutBase64 is the end-to-end replacement for
// the base64 MCP path: mint a ticket with every release field declared up
// front, then stream the exact archive bytes to the one-time URL the way an
// agent's own terminal (curl/Invoke-WebRequest) would, with no file content
// ever passing through a tool call.
func TestUploadTicketPublishesWithoutBase64(t *testing.T) {
	f := newRealFixture(t)
	project := f.project(t, "ticket-pub")
	_, key := f.token(t, project.ID, []string{security.ActionVersionsWrite, security.ActionVersionsRead}, 1000)
	archive := archiveFixture(t)
	sum := sha256.Sum256(archive)
	body := `{"version_number":"1.0.0","mc_versions":["1.21"],"loaders":["fabric"],"filename":"mod.jar","sha256":"` + hex.EncodeToString(sum[:]) + `","size":` + strconv.Itoa(len(archive)) + `}`
	created := f.do("POST", "/api/v1/projects/"+project.ID+"/versions/upload-ticket", body, key, false)
	if created.Code != 201 {
		t.Fatalf("create ticket: %d %s", created.Code, created.Body.String())
	}
	_, uploadPath := decodeTicket(t, created.Body.Bytes())
	uploaded := f.do("PUT", uploadPath, string(archive), "", false)
	if uploaded.Code != 201 {
		t.Fatalf("consume ticket: %d %s", uploaded.Code, uploaded.Body.String())
	}
	var response struct {
		Data struct {
			VersionNumber string   `json:"version_number"`
			Loaders       []string `json:"loaders"`
			MCVersions    []string `json:"mc_versions"`
			Published     bool     `json:"published"`
		} `json:"data"`
	}
	if err := json.Unmarshal(uploaded.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Data.VersionNumber != "1.0.0" || len(response.Data.Loaders) != 1 || response.Data.Loaders[0] != "fabric" {
		t.Fatalf("unexpected published release: %s", uploaded.Body.String())
	}
	// Single use: retrying the exact same request against the same ticket must fail.
	again := f.do("PUT", uploadPath, string(archive), "", false)
	if again.Code == 200 || again.Code == 201 {
		t.Fatalf("ticket was reusable: %d %s", again.Code, again.Body.String())
	}
}

func TestUploadTicketInspectsWithoutBase64(t *testing.T) {
	f := newRealFixture(t)
	archive := archiveFixture(t)
	sum := sha256.Sum256(archive)
	body := `{"filename":"mod.jar","sha256":"` + hex.EncodeToString(sum[:]) + `","size":` + strconv.Itoa(len(archive)) + `}`
	created := f.do("POST", "/api/v1/projects/inspect-ticket", body, "", true)
	if created.Code != 201 {
		t.Fatalf("create ticket: %d %s", created.Code, created.Body.String())
	}
	_, uploadPath := decodeTicket(t, created.Body.Bytes())
	uploaded := f.do("PUT", uploadPath, string(archive), "", false)
	if uploaded.Code != 200 {
		t.Fatalf("consume ticket: %d %s", uploaded.Code, uploaded.Body.String())
	}
	var response struct {
		Data struct {
			ModID      string   `json:"mod_id"`
			MCVersions []string `json:"mc_versions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(uploaded.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Data.ModID != "testmod" {
		t.Fatalf("unexpected inspection: %s", uploaded.Body.String())
	}
}

// TestUploadTicketRejectsContentNotMatchingDeclaredHash proves the stream is
// revalidated against the sha256 the ticket was minted with, and that a
// mismatch burns the ticket rather than leaving it open to a second guess.
func TestUploadTicketRejectsContentNotMatchingDeclaredHash(t *testing.T) {
	f := newRealFixture(t)
	archive := archiveFixture(t)
	sum := sha256.Sum256(archive)
	body := `{"filename":"mod.jar","sha256":"` + hex.EncodeToString(sum[:]) + `","size":` + strconv.Itoa(len(archive)) + `}`
	created := f.do("POST", "/api/v1/projects/inspect-ticket", body, "", true)
	if created.Code != 201 {
		t.Fatalf("create ticket: %d %s", created.Code, created.Body.String())
	}
	_, uploadPath := decodeTicket(t, created.Body.Bytes())
	tampered := append(append([]byte{}, archive...), 0)
	wrongSize := f.do("PUT", uploadPath, string(tampered), "", false)
	if wrongSize.Code != 400 {
		t.Fatalf("mismatched content accepted: %d %s", wrongSize.Code, wrongSize.Body.String())
	}
	// Burned: even the original, correct bytes cannot be retried against it.
	retry := f.do("PUT", uploadPath, string(archive), "", false)
	if retry.Code == 200 || retry.Code == 201 {
		t.Fatalf("burned ticket still accepted a retry: %d %s", retry.Code, retry.Body.String())
	}
}

// TestUploadTicketRequiresTheProjectScopeAPublishWouldNeed proves a ticket
// cannot be minted outside the authorization an equivalent direct upload
// already requires.
func TestUploadTicketRequiresTheProjectScopeAPublishWouldNeed(t *testing.T) {
	f := newRealFixture(t)
	allowed := f.project(t, "ticket-scope-a")
	other := f.project(t, "ticket-scope-b")
	_, key := f.token(t, allowed.ID, []string{security.ActionVersionsWrite}, 1000)
	body := `{"version_number":"1.0.0","mc_versions":["1.21"],"loaders":["fabric"],"filename":"mod.jar","sha256":"` + strings.Repeat("a", 64) + `","size":10}`
	denied := f.do("POST", "/api/v1/projects/"+other.ID+"/versions/upload-ticket", body, key, false)
	if denied.Code != 403 {
		t.Fatalf("cross-project ticket minted: %d %s", denied.Code, denied.Body.String())
	}
}
