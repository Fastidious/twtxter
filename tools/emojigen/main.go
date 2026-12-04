// Command emojigen writes internal/emoji/gemoji.txt, the emoji shortcodes
// the composer completes, from GitHub's gemoji database:
//
//	go generate ./internal/emoji
//
// It downloads db/emoji.json at a pinned gemoji tag, or reads it from -in.
// Each line of the output is an emoji, its name and its shortcodes, tab
// separated, in gemoji's order (Unicode's), after gemoji's MIT notice.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
)

const (
	tag     = "v4.1.0"
	dataURL = "https://raw.githubusercontent.com/github/gemoji/" + tag + "/db/emoji.json"
)

// notice is gemoji's license, which its data carries wherever it goes.
const notice = `Copyright (c) 2019 GitHub, Inc.

Permission is hereby granted, free of charge, to any person
obtaining a copy of this software and associated documentation
files (the "Software"), to deal in the Software without
restriction, including without limitation the rights to use,
copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the
Software is furnished to do so, subject to the following
conditions:

The above copyright notice and this permission notice shall be
included in all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND,
EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES
OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND
NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT
HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY,
WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING
FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR
OTHER DEALINGS IN THE SOFTWARE.`

type entry struct {
	Emoji       string   `json:"emoji"`
	Description string   `json:"description"`
	Aliases     []string `json:"aliases"`
}

func main() {
	in := flag.String("in", "", "gemoji's db/emoji.json (default: download "+tag+")")
	out := flag.String("out", "gemoji.txt", "output file")
	flag.Parse()

	data, err := read(*in)
	if err != nil {
		log.Fatal(err)
	}
	var entries []entry
	if err := json.Unmarshal(data, &entries); err != nil {
		log.Fatalf("parsing gemoji: %v", err)
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "# Emoji shortcodes from gemoji %s (https://github.com/github/gemoji),\n", tag)
	b.WriteString("# written by tools/emojigen: emoji, name, shortcodes.\n#\n")
	for _, l := range strings.Split(notice, "\n") {
		b.WriteString(strings.TrimRight("# "+l, " ") + "\n")
	}
	n := 0
	for _, e := range entries {
		if e.Emoji == "" || len(e.Aliases) == 0 || strings.ContainsAny(e.Emoji+e.Description, "\t\n") {
			continue
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\n", e.Emoji, e.Description, strings.Join(e.Aliases, " "))
		n++
	}
	if n == 0 {
		log.Fatal("gemoji: no emoji")
	}
	if err := os.WriteFile(*out, b.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %d emoji to %s", n, *out)
}

func read(path string) ([]byte, error) {
	if path != "" {
		return os.ReadFile(path)
	}
	resp, err := http.Get(dataURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", dataURL, resp.Status)
	}
	return io.ReadAll(resp.Body)
}
