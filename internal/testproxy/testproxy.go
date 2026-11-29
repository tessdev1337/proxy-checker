// Package testproxy runs throwaway HTTP, SOCKS4 and SOCKS5 proxies on
// 127.0.0.1, plus an https check page, so tests never touch the internet.
package testproxy

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// Origin starts an https server answering like httpbin.org/ip, and returns its
// URL and a TLS config that trusts it.
func Origin(t testing.TB, handler http.HandlerFunc) (string, *tls.Config) {
	if handler == nil {
		handler = func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"origin": "10.9.8.7, 203.0.113.9"}`)
		}
	}
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return server.URL + "/ip", &tls.Config{RootCAs: roots}
}

// Options change how a proxy behaves.
type Options struct {
	Username, Password string        // required when Username is set
	Seen               chan<- string // receives the requested target
}

// Listen serves each connection with handle and returns the port.
func Listen(t testing.TB, handle func(net.Conn)) uint16 {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				handle(conn)
			}()
		}
	}()
	return uint16(listener.Addr().(*net.TCPAddr).Port)
}

func relay(client net.Conn, reader io.Reader, server net.Conn) {
	defer server.Close()
	go func() {
		io.Copy(server, reader)
		server.Close()
	}()
	io.Copy(client, server)
}

func (o Options) report(target string) {
	if o.Seen != nil {
		o.Seen <- target
	}
}

// HTTP is a CONNECT proxy.
func HTTP(t testing.TB, o Options) uint16 {
	return Listen(t, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		request, err := http.ReadRequest(reader)
		if err != nil || request.Method != http.MethodConnect {
			return
		}
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte(o.Username+":"+o.Password))
		if o.Username != "" && request.Header.Get("Proxy-Authorization") != want {
			io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n")
			return
		}
		o.report(request.Host)
		server, err := net.Dial("tcp", request.Host)
		if err != nil {
			return
		}
		io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
		relay(conn, reader, server)
	})
}

// SOCKS4 also speaks SOCKS4a.
func SOCKS4(t testing.TB, o Options) uint16 {
	return Listen(t, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		var head [8]byte
		if _, err := io.ReadFull(reader, head[:]); err != nil || head[0] != 4 || head[1] != 1 {
			return
		}
		user, err := reader.ReadString(0)
		if err != nil {
			return
		}
		host := net.IP(head[4:8]).String()
		if head[4] == 0 && head[5] == 0 && head[6] == 0 && head[7] != 0 {
			name, err := reader.ReadString(0)
			if err != nil {
				return
			}
			host = name[:len(name)-1]
		}
		if o.Username != "" && user[:len(user)-1] != o.Username {
			conn.Write([]byte{0, 0x5b, 0, 0, 0, 0, 0, 0})
			return
		}
		target := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(head[2:4]))))
		o.report(target)
		server, err := net.Dial("tcp", target)
		if err != nil {
			return
		}
		conn.Write([]byte{0, 0x5a, 0, 0, 0, 0, 0, 0})
		relay(conn, reader, server)
	})
}

// SOCKS5 supports no authentication or username and password.
func SOCKS5(t testing.TB, o Options) uint16 {
	return Listen(t, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		read := func(n int) []byte {
			data := make([]byte, n)
			if _, err := io.ReadFull(reader, data); err != nil {
				return nil
			}
			return data
		}
		head := read(2)
		if head == nil || head[0] != 5 || read(int(head[1])) == nil {
			return
		}
		if o.Username == "" {
			conn.Write([]byte{5, 0})
		} else {
			conn.Write([]byte{5, 2})
			version := read(2)
			if version == nil {
				return
			}
			user := read(int(version[1]))
			length := read(1)
			if length == nil {
				return
			}
			password := read(int(length[0]))
			if string(user) != o.Username || string(password) != o.Password {
				conn.Write([]byte{1, 1})
				return
			}
			conn.Write([]byte{1, 0})
		}
		request := read(4)
		if request == nil {
			return
		}
		var host string
		switch request[3] {
		case 1:
			host = net.IP(read(4)).String()
		case 3:
			length := read(1)
			if length == nil {
				return
			}
			host = string(read(int(length[0])))
		case 4:
			host = net.IP(read(16)).String()
		default:
			return
		}
		port := read(2)
		if port == nil {
			return
		}
		target := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port))))
		o.report(target)
		server, err := net.Dial("tcp", target)
		if err != nil {
			return
		}
		conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
		relay(conn, reader, server)
	})
}
