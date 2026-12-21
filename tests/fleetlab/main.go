// This test-only adapter runs inside a networkless Linux container. It forwards
// TLS bytes from the test's loopback port over Docker exec's stdin/stdout.
// Only one local connection is active at a time. It has no outbound dialer.
package main

import (
	"encoding/binary"
	"io"
	"net"
	"os"
	"strconv"
)

func frame(b []byte) error {
	if err := binary.Write(os.Stdout, binary.BigEndian, uint32(len(b))); err != nil {
		return err
	}
	_, err := os.Stdout.Write(b)
	return err
}
func main() {
	port, err := strconv.ParseUint(os.Args[1], 10, 16)
	if err != nil || port < 1024 {
		panic("invalid test port")
	}
	l, err := net.Listen("tcp4", "127.0.0.1:"+os.Args[1])
	if err != nil {
		panic(err)
	}
	defer l.Close()
	if frame(nil) != nil {
		return
	}
	for {
		c, e := l.Accept()
		if e != nil {
			return
		}
		finished := make(chan error, 1)
		go func() {
			defer c.Close()
			for {
				var n uint32
				err := binary.Read(os.Stdin, binary.BigEndian, &n)
				if err != nil || n == 0 || n > 1<<20 {
					finished <- err
					return
				}
				b := make([]byte, n)
				if _, err = io.ReadFull(os.Stdin, b); err != nil {
					finished <- err
					return
				}
				_, _ = c.Write(b)
			}
		}()
		b := make([]byte, 32768)
		for {
			n, err := c.Read(b)
			if n > 0 && frame(b[:n]) != nil {
				return
			}
			if err != nil {
				break
			}
		}
		if frame(nil) != nil || <-finished != nil {
			return
		}
	}
}
