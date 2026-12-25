package sia

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/rs/zerolog"
)

const (
	maxSIAFrameBytes  = 8192
	maxSIAConnections = 64
	siaWriteTimeout   = 5 * time.Second
)

var errFrameTooLarge = errors.New("SIA frame exceeded maximum size")

type Handler func(ctx context.Context, raw []byte, remoteAddr string) ([]byte, error)

type Server struct {
	addr        string
	readTimeout time.Duration
	handler     Handler
	log         zerolog.Logger
}

func NewServer(addr string, readTimeout time.Duration, handler Handler, log zerolog.Logger) *Server {
	return &Server{addr: addr, readTimeout: readTimeout, handler: handler, log: log}
}

func (s *Server) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	defer listener.Close()

	s.log.Info().Str("addr", listener.Addr().String()).Msg("SIA listener started")
	stopListen := context.AfterFunc(ctx, func() {
		_ = listener.Close()
	})
	defer stopListen()

	sem := make(chan struct{}, maxSIAConnections)
	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			s.log.Error().Err(err).Msg("accept SIA connection")
			continue
		}
		select {
		case sem <- struct{}{}:
			wg.Go(func() {
				defer func() { <-sem }()
				s.handleConn(ctx, conn)
			})
		default:
			s.log.Warn().Str("remote", conn.RemoteAddr().String()).Msg("SIA connection limit reached; rejecting client")
			_ = conn.Close()
		}
	}
}

func (s *Server) handleConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	stopConn := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	defer stopConn()

	remote := conn.RemoteAddr().String()
	log := s.log.With().Str("remote", remote).Logger()
	log.Debug().Msg("SIA connection opened")
	defer log.Debug().Msg("SIA connection closed")

	reader := bufio.NewReaderSize(conn, maxSIAFrameBytes)
	for {
		if s.readTimeout > 0 {
			_ = conn.SetReadDeadline(time.Now().Add(s.readTimeout))
		}
		frame, err := readBoundedFrame(reader, maxSIAFrameBytes)
		if len(frame) > 0 {
			response, handleErr := s.handler(ctx, frame, remote)
			if handleErr != nil {
				log.Warn().Err(handleErr).Msg("SIA frame handled with error")
			}
			if len(response) > 0 {
				_ = conn.SetWriteDeadline(time.Now().Add(siaWriteTimeout))
				if _, writeErr := conn.Write(response); writeErr != nil {
					log.Warn().Err(writeErr).Msg("write SIA response")
					return
				}
			}
		}
		if err == nil {
			continue
		}
		if errors.Is(err, io.EOF) || ctx.Err() != nil {
			return
		}
		if errors.Is(err, errFrameTooLarge) {
			log.Warn().Msg("closing SIA connection after oversized frame")
			return
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return
		}
		log.Warn().Err(fmt.Errorf("read SIA frame: %w", err)).Msg("read SIA frame")
		return
	}
}

func readBoundedFrame(reader *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf bytes.Buffer
	for {
		fragment, err := reader.ReadSlice('\r')
		if len(fragment) > 0 {
			if buf.Len()+len(fragment) > maxBytes {
				return nil, errFrameTooLarge
			}
			buf.Write(fragment)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return buf.Bytes(), err
	}
}
