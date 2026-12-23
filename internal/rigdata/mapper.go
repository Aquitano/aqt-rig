package rigdata

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/Aquitano/aqt-rig/internal/config"
)

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		ProjectHandle  string `json:"projectHandle"`
		ConfigFileName string `json:"configFileName"`
		FileName       string `json:"fileName"`
		Content        string `json:"content"`
	} `json:"params"`
}

// Project holds the types of one checkout for the lifetime of a TypeScript project.
type Project struct {
	Text     string
	Machines string
	Watched  []string
	Err      error
	Close    func()
}

// Serve handles TypeScript 7.1's content mapper protocol over framed JSON-RPC.
func Serve(input io.Reader, output io.Writer, open func(string) Project) error {
	projects := session{}
	defer func() {
		for handle := range projects {
			projects.close(handle)
		}
	}()
	reader := bufio.NewReader(input)
	for {
		body, err := readMessage(reader)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read content mapper request: %w", err)
		}
		var req request
		if err := json.Unmarshal(body, &req); err != nil {
			return fmt.Errorf("decode content mapper request: %w", err)
		}
		if req.ID == nil {
			continue
		}
		response := projects.reply(req, open)
		data, err := json.Marshal(response)
		if err != nil {
			return fmt.Errorf("encode content mapper response: %w", err)
		}
		if _, err := fmt.Fprintf(output, "Content-Length: %d\r\n\r\n%s", len(data), data); err != nil {
			return fmt.Errorf("send content mapper response: %w", err)
		}
	}
}

type session map[string]Project

func (projects session) close(handle string) {
	if stop := projects[handle].Close; stop != nil {
		stop()
	}
	delete(projects, handle)
}

func (projects session) reply(req request, open func(string) Project) map[string]any {
	response := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	handle := req.Params.ProjectHandle
	switch req.Method {
	case "initialize":
		response["result"] = map[string]any{"protocolVersion": 1, "positionEncoding": "utf-8", "diagnosticSource": "RIG"}
	case "openProject":
		projects.close(handle)
		repo := filepath.Dir(req.Params.ConfigFileName)
		var project Project
		if open != nil && filepath.IsAbs(repo) && MapperReady(repo) {
			project = open(repo)
		}
		projects[handle] = project
		identity := sha256.Sum256([]byte(project.Text + fmt.Sprint(project.Err)))
		response["result"] = map[string]any{"configIdentity": hex.EncodeToString(identity[:]), "watchedFiles": project.Watched}
	case "transform":
		if filepath.Ext(req.Params.FileName) == ".aqt" {
			p := projects[handle]
			switch {
			case p.Err != nil:
				response["result"] = problem(req.Params.Content, p.Err)
			case p.Text == "":
				response["result"] = problem(req.Params.Content, errors.New("run aqt-rig --repo . validate to set up the TypeScript mapper"))
			default:
				response["result"] = map[string]any{"extension": ".ts", "text": p.Text}
			}
		} else {
			machines := projects[handle].Machines
			check := machines != "" && filepath.ToSlash(req.Params.FileName) == machines
			response["result"] = transform(req.Params.FileName, req.Params.Content, check)
		}
	case "closeProject":
		projects.close(handle)
		response["result"] = nil
	default:
		response["error"] = map[string]any{"code": -32601, "message": "unknown content mapper method"}
	}
	return response
}

func readMessage(reader *bufio.Reader) ([]byte, error) {
	size := 0
	for first := true; ; first = false {
		header, err := reader.ReadSlice('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && (!first || len(header) > 0) {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		line := strings.TrimSpace(string(header))
		if line == "" {
			break
		}
		if key, val, _ := strings.Cut(line, ":"); strings.EqualFold(key, "Content-Length") {
			size, err = strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				return nil, err
			}
		}
	}
	if size <= 0 || size > 32<<20 {
		return nil, fmt.Errorf("invalid content length %d", size)
	}
	body := make([]byte, size)
	_, err := io.ReadFull(reader, body)
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return body, err
}

func transform(name, content string, machines bool) map[string]any {
	var root yaml.Node
	literal, err := parse(name, []byte(content), &root)
	if err != nil {
		// An optional machines.yaml can contain just comments.
		var node yaml.Node
		if machines && yaml.Unmarshal([]byte(content), &node) == nil && node.IsZero() {
			return map[string]any{"extension": ".ts", "text": "export default undefined;"}
		}
		return problem(content, err)
	}
	text := "const data = { value: " + string(literal) + " } as const; export default data.value;"
	result := map[string]any{"extension": ".ts", "text": text}
	if machines && len(root.Content) == 1 {
		result["text"], result["mappings"] = checkProfiles(text, content, root.Content[0])
	}
	return result
}

// Map each virtual string to its YAML line for diagnostics only. A TypeScript
// quick fix that replaces the whole line would also remove the machine id.
func checkProfiles(module, content string, top *yaml.Node) (string, [][6]int) {
	var text strings.Builder
	text.WriteString(module)
	text.WriteString(`
type Name = import("aqt-rig").ProfileNames<typeof import("./rig.ts").default>;
[`)
	mappings := [][6]int{}
	start, line := 0, 1
	for number, profile := range config.AssignedProfiles(top) {
		offset, length := sourceLine(content[start:], number-line+1)
		start, line = start+offset, number
		name, _ := json.Marshal(profile)
		mappings = append(mappings, [6]int{text.Len(), len(name), start, length, 1, 0})
		text.Write(name)
		text.WriteByte(',')
	}
	text.WriteString("] satisfies readonly Name[];")
	return text.String(), mappings
}

func sourceLine(content string, number int) (int, int) {
	start := 0
	for range number - 1 {
		n := strings.IndexAny(content[start:], "\r\n")
		if n < 0 {
			break
		}
		start += n + 1
		if strings.HasPrefix(content[start-1:], "\r\n") {
			start++
		}
	}
	length := strings.IndexAny(content[start:], "\r\n")
	if length < 0 {
		length = len(content) - start
	}
	return start, length
}

func problem(content string, err error) map[string]any {
	start, length := sourceLine(content, Line(err))
	return map[string]any{
		"extension": ".ts", "text": "declare const data: any; export default data;",
		"diagnostics": []any{map[string]any{"start": start, "length": length, "messageText": err.Error(), "code": 1}},
	}
}
