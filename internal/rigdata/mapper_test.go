package rigdata_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/rigdata"
)

func TestMapperReadsEachEditorBuffer(t *testing.T) {
	t.Parallel()
	var in, out bytes.Buffer
	for i, content := range []string{"theme = 'dark'", "theme = 'light'", "theme = '日'\ninvalid = !"} {
		req := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"transform","params":{"fileName":"unsaved.toml","content":%q}}`, i, content)
		fmt.Fprintf(&in, "Content-Length: %d\r\n\r\n%s", len(req), req)
	}
	if err := rigdata.Serve(&in, &out, nil); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(&out)
	for i, want := range []string{`"dark"`, `"light"`, ""} {
		var n int
		if _, err := fmt.Fscanf(reader, "Content-Length: %d\r\n\r\n", &n); err != nil {
			t.Fatal(err)
		}
		body := make([]byte, n)
		if _, err := io.ReadFull(reader, body); err != nil {
			t.Fatal(err)
		}
		var response struct {
			ID     int
			Result struct {
				Text        string
				Diagnostics []struct{ Start, Length int }
			}
		}
		if err := json.Unmarshal(body, &response); err != nil || response.ID != i || !strings.Contains(response.Result.Text, want) {
			t.Fatalf("unexpected reply %s (%v)", body, err)
		}
		if d := response.Result.Diagnostics; want == "" && (len(d) != 1 || d[0].Start != len("theme = '日'\n") || d[0].Length != len("invalid = !")) {
			t.Errorf("diagnostic in UTF-8 bytes: %s", body)
		}
	}
}

func TestMapperRejectsBrokenFrames(t *testing.T) {
	t.Parallel()
	for _, message := range []string{"Content-L", "Content-Length: 42\r\n\r\n", "Content-Length: -1\r\n\r\n", "Content-Length: 999999999\r\n\r\n"} {
		if err := rigdata.Serve(strings.NewReader(message), io.Discard, nil); err == nil {
			t.Errorf("accepted %q", message)
		}
	}
}
