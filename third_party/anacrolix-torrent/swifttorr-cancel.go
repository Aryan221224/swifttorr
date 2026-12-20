package torrent

// SwiftTorr addition (not in upstream anacrolix/torrent v1.66.2).

// CancelRequestsBelow cancels the outstanding block requests, on every peer, for pieces whose
// effective priority is now below min. Unlike DisallowDataDownload it keeps the connections
// interested, so peers stay connected; the freed request slots are refilled straight away in
// priority order. A streaming player uses it after a seek: without it, every peer's queue is
// still full of requests for the old position and those arrive first.
func (t *Torrent) CancelRequestsBelow(min PiecePriority) (n int) {
	t.cl.lock()
	defer t.cl.unlock()
	if !t.haveInfo() {
		return 0
	}
	for c := range t.conns {
		// cancel() shrinks the peer's request allowance by one per request, as if the peer were
		// struggling; it isn't, so keep the allowance (otherwise peers drop to ~1 request in flight)
		peak := c.peakRequests
		for r := range c.requestIndexes().Requests.IterateBitmapSnapshot {
			if t.piece(t.pieceIndexOfRequestIndex(r)).effectivePriority() < min {
				c.cancel(r)
				n++
			}
		}
		c.peakRequests = peak
		c.onNeedUpdateRequests("CancelRequestsBelow")
	}
	return
}
