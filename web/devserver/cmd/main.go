//go:build devserver

// Command devserver serves the web UI with a fake LGTMe API:
//
//	go run -tags devserver ./web/devserver/cmd
//
// It prints a URL to open. Use -dist web/dist to serve the files on disk (re-run
// `go generate ./web/...` and reload to see changes) instead of the embedded build.
package main

import (
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/akshaysangma/lgtme/web"
	"github.com/akshaysangma/lgtme/web/devserver"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8484", "listen address")
	dist := flag.String("dist", "", "serve the UI from this directory instead of the embedded build")
	flag.Parse()

	var files fs.FS
	if *dist != "" {
		files = os.DirFS(*dist)
	} else {
		sub, err := fs.Sub(web.Dist, "dist")
		if err != nil {
			log.Fatal(err)
		}
		files = sub
	}
	s := devserver.New(files, devserver.Options{})
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	base := "http://" + ln.Addr().String()
	fmt.Printf("LGTMe dev server (fake API) on %s\n\n", base)
	fmt.Printf("  home:    %s/#k=%s\n", base, s.NewKey())
	fmt.Printf("  review:  %s/#k=%s&pr=acme/payments/482\n", base, s.NewKey())
	fmt.Printf("  own PR:  %s/#k=%s&pr=acme/payments/479\n\n", base, s.NewKey())
	fmt.Println("Each link works once (like `lgtme open`). Restart for new ones.")
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.Serve(ln))
}
