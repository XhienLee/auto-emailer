// Command fakegoogle runs the fake Google server by itself, for trying Auto Emailer with no Google account.
//
//	go run ./cmd/fakegoogle
//	AUTOEMAILER_FAKE_GOOGLE=http://127.0.0.1:PORT go run ./cmd/autoemailer
//
// It makes one sample form. Add a response with:
//
//	curl -X POST http://127.0.0.1:PORT/_fake/forms/sample-form-0000000001/responses -d '{"Name":"Ana","Email":"ana@example.com"}'
//
// and see what the app "sent" at http://127.0.0.1:PORT/_fake/sent
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"

	"autoemailer/internal/fakegoogle"
)

func main() {
	port := flag.Int("port", 0, "port to listen on (default: any free one)")
	flag.Parse()
	f := fakegoogle.New()
	f.AddForm("sample-form-0000000001", "Sample form", "Name", "Email", "College")
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	base := "http://" + ln.Addr().String()
	fmt.Println("Fake Google is running. Nothing here is real: no account, no real emails.")
	fmt.Println("Start the app with:  AUTOEMAILER_FAKE_GOOGLE=" + base)
	fmt.Println("Sample form id:      sample-form-0000000001")
	log.Fatal(http.Serve(ln, f.Handler()))
}
