package knovia

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/websocket"
	"testing"
)

func TestCollaborationRejectsForeignOrigin(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "协作")
	request := httptest.NewRequest("GET", "http://knovia.test"+p.api()+"/collaboration", nil)
	request.Header.Set("Origin", "https://another.test")
	request.Header.Set("Upgrade", "websocket")
	response := httptest.NewRecorder()
	f.app.ServeHTTP(response, request)
	if response.Code != 403 {
		t.Fatalf("cross-origin request got %d", response.Code)
	}
}

func TestCollaborationSubscribersAreIsolatedByPage(t *testing.T) {
	var hub collaborationHub
	a, stopA := hub.subscribe(1)
	defer stopA()
	b, stopB := hub.subscribe(2)
	defer stopB()
	hub.publish(1, revisionNotice{Revision: 2, Epoch: 1})
	select {
	case update := <-a:
		if update.Revision != 2 || update.Epoch != 1 {
			t.Fatalf("unexpected update: %+v", update)
		}
	default:
		t.Fatal("missing revision")
	}
	select {
	case update := <-b:
		t.Fatalf("received another page's update: %+v", update)
	default:
	}
}

type socketResponse struct {
	*httptest.ResponseRecorder
	pipe   net.Conn
	reader *bufio.Reader
}

func (s socketResponse) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return s.pipe, bufio.NewReadWriter(s.reader, bufio.NewWriter(s.pipe)), nil
}

func TestCollaborationNotifiesAfterPersistedSave(t *testing.T) {
	f := setupFixture(t)
	p := f.page(1, 0, "协作")
	clientPipe, serverPipe := net.Pipe()
	defer clientPipe.Close()
	defer serverPipe.Close()
	deadline := time.Now().Add(5 * time.Second)
	if err := clientPipe.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := serverPipe.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		defer serverPipe.Close()
		reader := bufio.NewReader(serverPipe)
		request, err := http.ReadRequest(reader)
		if err == nil {
			f.app.ServeHTTP(socketResponse{httptest.NewRecorder(), serverPipe, reader}, request)
		}
		done <- err
	}()
	config, err := websocket.NewConfig("ws://knovia.test"+p.api()+"/collaboration", "http://knovia.test")
	if err != nil {
		t.Fatal(err)
	}
	address, err := url.Parse("http://knovia.test")
	if err != nil {
		t.Fatal(err)
	}
	var cookies []string
	for _, cookie := range f.admin.Jar.Cookies(address) {
		cookies = append(cookies, cookie.Name+"="+cookie.Value)
	}
	config.Header.Set("Cookie", strings.Join(cookies, "; "))
	conn, err := websocket.NewClient(config, clientPipe)
	if err != nil {
		t.Fatal(err)
	}
	var notice revisionNotice
	if err := websocket.JSON.Receive(conn, &notice); err != nil || notice.Revision != 0 || !notice.Writable {
		t.Fatalf("initial notice: %+v, %v", notice, err)
	}
	f.request(f.admin, "PUT", p.api(), 200, saveInput{Title: p.Title, HTML: "<p>更新</p>", Body: "更新", State: "AAECAw==", Delta: "AQ=="}, &p)
	if err := websocket.JSON.Receive(conn, &notice); err != nil || notice.Revision != p.Revision || notice.Delta != "AQ==" || notice.StateHash != digest("AAECAw==") {
		t.Fatalf("committed notice: %+v, %v", notice, err)
	}
	clientPipe.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
