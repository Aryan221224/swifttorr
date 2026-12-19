package main

import (
	"net/netip"
	"strconv"

	"github.com/anacrolix/torrent/bencode"
)

func bencodeMarshal(v any) ([]byte, error) { return bencode.Marshal(v) }
func bytesItoa(n int) (string, error)      { return strconv.Itoa(n), nil }
func mustAddr(s string) netip.AddrPort     { return netip.MustParseAddrPort(s) }
