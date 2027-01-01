// Command dictgen fetches the dictionary twtxter comes with, British
// English, from SCOWL (http://wordlist.aspell.net):
//
//	go generate ./spell
//
// It writes Hunspell's en_GB.aff and en_GB.dic, the latter compressed, with
// SCOWL's README, which has its licence; and en_GB.common.gz, SCOWL's most
// used words (its level 10), an empty line and the next most used (level
// 20), to rank suggestions by.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

const (
	version  = "2020.12.07"
	base     = "https://downloads.sourceforge.net/project/wordlist/"
	dictURL  = base + "speller/" + version + "/hunspell-en_GB-ise-" + version + ".zip"
	scowlURL = base + "SCOWL/" + version + "/scowl-" + version + ".tar.gz"
)

func main() {
	log.SetFlags(0)
	if err := run(); err != nil {
		log.Fatal("dictgen: ", err)
	}
}

func run() error {
	b, err := get(dictURL)
	if err != nil {
		return err
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return err
	}
	for from, to := range map[string]string{
		"en_GB-ise.aff":        "en_GB.aff",
		"en_GB-ise.dic":        "en_GB.dic.gz",
		"README_en_GB-ise.txt": "README_en_GB-ise.txt",
	} {
		f, err := z.Open(from)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(f)
		if err != nil {
			return err
		}
		if err := write(to, b); err != nil {
			return err
		}
	}

	if b, err = get(scowlURL); err != nil {
		return err
	}
	levels, err := common(b)
	if err != nil {
		return err
	}
	return write("en_GB.common.gz", []byte(strings.Join(levels[0], "\n")+"\n\n"+strings.Join(levels[1], "\n")+"\n"))
}

// common returns the words of SCOWL's levels 10 and 20.
func common(tgz []byte) (levels [2][]string, err error) {
	gz, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return levels, err
	}
	for t := tar.NewReader(gz); ; {
		h, err := t.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return levels, err
		}
		dir, name := path.Split(h.Name)
		if path.Base(dir) != "final" {
			continue
		}
		name, level, _ := strings.Cut(name, ".")
		if name != "english-words" && name != "british-words" && name != "english-contractions" && name != "english-upper" {
			continue
		}
		i := slices.Index([]string{"10", "20"}, level)
		if i < 0 {
			continue
		}
		b, err := io.ReadAll(charmap.ISO8859_1.NewDecoder().Reader(t))
		if err != nil {
			return levels, err
		}
		levels[i] = append(levels[i], strings.Fields(strings.ToLower(string(b)))...)
	}
	for i := range levels {
		if len(levels[i]) == 0 {
			return levels, fmt.Errorf("no common words in %s", scowlURL)
		}
		slices.Sort(levels[i])
		levels[i] = slices.Compact(levels[i])
	}
	return levels, nil
}

func get(url string) ([]byte, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

func write(name string, b []byte) error {
	if strings.HasSuffix(name, ".gz") {
		var buf bytes.Buffer
		gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if err != nil {
			return err
		}
		if _, err := gz.Write(b); err != nil {
			return err
		}
		if err := gz.Close(); err != nil {
			return err
		}
		b = buf.Bytes()
	}
	return os.WriteFile(name, b, 0o644)
}
