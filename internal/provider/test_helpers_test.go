package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// redirectTransport rewrites all requests to point at the test server.
type redirectTransport struct {
	server *httptest.Server
}

func (t *redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req.URL.Scheme = "http"
	req.URL.Host = t.server.Listener.Addr().String()
	return http.DefaultTransport.RoundTrip(req)
}

// newTestClient creates a FirestoreClient that routes all HTTP requests to the given test server.
func newTestClient(server *httptest.Server) *FirestoreClient {
	return &FirestoreClient{
		HTTPClient: &http.Client{Transport: &redirectTransport{server: server}},
		Project:    "test-project",
		Database:   "(default)",
	}
}

// recorded is the last request a fake Firestore server received.
type recorded struct {
	Method, Path, Query string
	Body                map[string]interface{}
}

// fakeFirestore returns a client whose requests go to a server that records the
// last one in rec and answers every request with status and body.
func fakeFirestore(t *testing.T, status int, body string, rec *recorded) *FirestoreClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*rec = recorded{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery}
		json.NewDecoder(r.Body).Decode(&rec.Body)
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return newTestClient(server)
}

// aliceFields is the Firestore form of {"age":30,"name":"Alice"}.
var aliceFields = map[string]interface{}{
	"name": map[string]interface{}{"stringValue": "Alice"},
	"age":  map[string]interface{}{"integerValue": "30"},
}

// aliceDoc is a Firestore REST response for the document at path holding aliceFields.
func aliceDoc(path string) string {
	b, _ := json.Marshal(firestoreDocumentResponse("projects/test-project/databases/(default)/documents/"+path, aliceFields))
	return string(b)
}

// firestoreDocumentResponse returns a standard Firestore document JSON response body.
func firestoreDocumentResponse(name string, fields map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"name":       name,
		"fields":     fields,
		"createTime": "2024-01-01T00:00:00Z",
		"updateTime": "2024-01-02T00:00:00Z",
	}
}
