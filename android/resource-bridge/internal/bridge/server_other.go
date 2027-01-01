//go:build !linux && !android

package bridge

import (
	"context"
	"errors"
)

var errUnixOnly = errors.New("resource daemon requires Android/Linux with Unix seqpacket and SCM_RIGHTS")

type Server struct{}

func CheckRuntime(string) error                { return errUnixOnly }
func LoadRuntimeConfig(string) (Config, error) { return Config{}, errUnixOnly }
func NewServer(Config) (*Server, error)        { return nil, errUnixOnly }
func (s *Server) Close()                       {}
func (s *Server) Serve(context.Context) error  { return errUnixOnly }
