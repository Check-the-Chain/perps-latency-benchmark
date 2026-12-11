package exchangetps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	DefaultAtlasWSURL        = "wss://ws.atlas.layerzero.network/market/ws"
	DefaultAtlasMarketRPCURL = "https://api.atlas.layerzero.network/market/rpc"

	defaultAtlasMaxMarkets      = 16
	atlasReadTimeout            = 60 * time.Second
	atlasPingInterval           = 25 * time.Second
	atlasMaxInterpolatedGap     = 2 * time.Minute
	atlasResetDetectWindow      = 2 * time.Second
	atlasMaxSaneInputsPerSecond = 10_000
	atlasHealthySessionDuration = 30 * time.Second
	atlasIncompleteBucketGrace  = 5 * time.Second
)

type AtlasCollector struct {
	WSURL         string
	MarketRPCURL  string
	HTTPClient    *http.Client
	MarketIDs     []int64
	MaxMarkets    int
	Aggregator    *Aggregator
	FlushInterval time.Duration

	mu                  sync.Mutex
	hasLastUpdate       bool
	lastUpdateID        int64
	lastTimestampMs     int64
	ignoreThroughBucket int64
}

type atlasRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type atlasTicker struct {
	MarketID      int64  `json:"marketId"`
	Symbol        string `json:"symbol"`
	TradeCount24h int64  `json:"tradeCount24h"`
}

type atlasMinuteAllocation struct {
	bucketUnix int64
	count      int64
}

type atlasFatalSessionError struct {
	err error
}

func (e atlasFatalSessionError) Error() string { return e.err.Error() }
func (e atlasFatalSessionError) Unwrap() error { return e.err }

func (c *AtlasCollector) Run(ctx context.Context, store *Store) error {
	if c.Aggregator == nil {
		return errors.New("aggregator is required")
	}
	if err := store.SetSourceMetadata(ctx, SourceMetadata{
		Venue:         "atlas",
		Quality:       SourceQualityStreamDerived,
		BucketSeconds: c.Aggregator.BucketSeconds(),
		Description:   "ATLAS matching-engine inputs per second (order book updates including places, cancels, and system inputs; not trades), derived from public market/ws order_book global updateId deltas (no public block txCount endpoint)",
	}); err != nil {
		return err
	}
	wsURL := c.WSURL
	if wsURL == "" {
		wsURL = DefaultAtlasWSURL
	}
	marketRPCURL := c.MarketRPCURL
	if marketRPCURL == "" {
		marketRPCURL = DefaultAtlasMarketRPCURL
	}
	flushInterval := c.FlushInterval
	if flushInterval <= 0 {
		flushInterval = time.Second
	}

	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-ticker.C:
				if err := c.flush(ctx, store); err != nil {
					log.Printf("atlas tps flush failed: %v", err)
				}
			case <-done:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	backoff := time.Second
reconnectLoop:
	for ctx.Err() == nil {
		startedAt := time.Now()
		err := c.runSession(ctx, wsURL, marketRPCURL)
		if ctx.Err() != nil {
			break
		}
		if time.Since(startedAt) >= atlasHealthySessionDuration {
			backoff = time.Second
		}
		log.Printf("atlas tps websocket disconnected: %v", err)
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			break reconnectLoop
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
	// Flush only finalized buckets on exit (all=false), matching HyperliquidCollector so
	// an incomplete current minute is never written as complete on shutdown.
	if err := c.flush(context.Background(), store); err != nil {
		return err
	}
	return ctx.Err()
}

// flush persists only buckets finalized by both wall-clock time and the latest observed
// ATLAS stream timestamp, preventing a stalled stream from flushing a partial minute
// before a >2m gap or disconnect drops it.
func (c *AtlasCollector) flush(ctx context.Context, store *Store) error {
	c.mu.Lock()
	hasLast := c.hasLastUpdate
	lastTsMs := c.lastTimestampMs
	c.mu.Unlock()
	if !hasLast || lastTsMs <= 0 {
		return nil
	}
	asOf := time.Now().UTC()
	streamTime := time.UnixMilli(lastTsMs).UTC()
	if streamTime.Before(asOf) {
		asOf = streamTime
	}
	return c.Aggregator.FlushAt(ctx, store, asOf, false)
}

func (c *AtlasCollector) runSession(ctx context.Context, wsURL, marketRPCURL string) error {
	marketIDs, err := c.resolveMarkets(ctx, marketRPCURL)
	if err != nil {
		return fmt.Errorf("discover atlas markets: %w", err)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	conn, resp, err := dialer.DialContext(ctx, wsURL, http.Header{})
	if err != nil {
		if resp != nil {
			return fmt.Errorf("dial %s: %w (status %s)", wsURL, err, resp.Status)
		}
		return fmt.Errorf("dial %s: %w", wsURL, err)
	}
	defer conn.Close()

	sessionDone := make(chan struct{})
	defer close(sessionDone)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-sessionDone:
		}
	}()

	conn.SetReadLimit(8 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(atlasReadTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(atlasReadTimeout))
	})

	for i, marketID := range marketIDs {
		if err := conn.WriteJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      i + 1,
			"method":  "atlas.subscribe",
			"params": map[string]any{
				"stream":   "order_book",
				"marketId": marketID,
			},
		}); err != nil {
			return fmt.Errorf("subscribe market %d: %w", marketID, err)
		}
	}

	go func() {
		pingTicker := time.NewTicker(atlasPingInterval)
		defer pingTicker.Stop()
		for {
			select {
			case <-pingTicker.C:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
					return
				}
			case <-sessionDone:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	log.Printf("atlas tps collector connected to %s (%d markets)", wsURL, len(marketIDs))
	c.resetSession()
	c.ignoreCurrentSessionStartBucket()
	defer c.dropIncompleteBucketsOnExit()

	state := &atlasSessionState{
		pendingSubs: len(marketIDs),
		activeSubs:  make(map[string]struct{}, len(marketIDs)),
	}
	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(atlasReadTimeout))
		_, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		if err := c.handleMessage(data, state); err != nil {
			var fatal atlasFatalSessionError
			if errors.As(err, &fatal) {
				return fatal.err
			}
			log.Printf("atlas tps ignored message: %v", err)
		}
	}
	return ctx.Err()
}

type atlasSessionState struct {
	pendingSubs int
	activeSubs  map[string]struct{}
}

func (c *AtlasCollector) resolveMarkets(ctx context.Context, marketRPCURL string) ([]int64, error) {
	if len(c.MarketIDs) > 0 {
		return dedupeAndCapMarkets(c.MarketIDs, c.maxMarkets()), nil
	}
	return c.fetchActiveMarkets(ctx, marketRPCURL, c.maxMarkets())
}

func (c *AtlasCollector) maxMarkets() int {
	if c.MaxMarkets > 0 {
		return c.MaxMarkets
	}
	return defaultAtlasMaxMarkets
}

func (c *AtlasCollector) fetchActiveMarkets(ctx context.Context, marketRPCURL string, limit int) ([]int64, error) {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "atlas.getTickers",
		"params":  map[string]any{},
	})
	if err != nil {
		return nil, err
	}
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, marketRPCURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		limited, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("atlas.getTickers status %d: %s", resp.StatusCode, string(limited))
	}
	var payload struct {
		Result []atlasTicker  `json:"result"`
		Error  *atlasRPCError `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	if payload.Error != nil {
		return nil, fmt.Errorf("atlas.getTickers rpc error %d: %s", payload.Error.Code, payload.Error.Message)
	}
	if len(payload.Result) == 0 {
		return nil, errors.New("atlas.getTickers returned no markets")
	}
	sort.Slice(payload.Result, func(i, j int) bool {
		if payload.Result[i].TradeCount24h != payload.Result[j].TradeCount24h {
			return payload.Result[i].TradeCount24h > payload.Result[j].TradeCount24h
		}
		return payload.Result[i].MarketID < payload.Result[j].MarketID
	})
	ids := make([]int64, 0, len(payload.Result))
	for _, ticker := range payload.Result {
		if ticker.MarketID > 0 {
			ids = append(ids, ticker.MarketID)
		}
	}
	ids = dedupeAndCapMarkets(ids, limit)
	if len(ids) == 0 {
		return nil, errors.New("atlas.getTickers returned no valid market IDs")
	}
	return ids, nil
}

func dedupeAndCapMarkets(ids []int64, limit int) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func (c *AtlasCollector) resetSession() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hasLastUpdate = false
	c.lastUpdateID = 0
	c.lastTimestampMs = 0
}

func (c *AtlasCollector) ignoreCurrentSessionStartBucket() {
	bucketUnix := time.Now().UTC().Truncate(time.Minute).Unix()
	c.mu.Lock()
	defer c.mu.Unlock()
	if bucketUnix > c.ignoreThroughBucket {
		c.ignoreThroughBucket = bucketUnix
	}
}

func (c *AtlasCollector) dropIncompleteBucketsOnExit() {
	now := time.Now().UTC()
	c.Aggregator.DropBucketAt(now)

	c.mu.Lock()
	hasLast := c.hasLastUpdate
	lastTsMs := c.lastTimestampMs
	c.mu.Unlock()
	if !hasLast || lastTsMs <= 0 {
		return
	}
	lastTime := time.UnixMilli(lastTsMs).UTC()
	bucketEnd := lastTime.Truncate(time.Minute).Add(time.Minute)
	if bucketEnd.Sub(lastTime) > atlasIncompleteBucketGrace {
		c.Aggregator.DropBucketAt(lastTime)
	}
}

func (c *AtlasCollector) handleMessage(data []byte, state *atlasSessionState) error {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *atlasRPCError  `json:"error"`
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		return err
	}
	if len(msg.ID) > 0 && string(msg.ID) != "null" {
		if state != nil && state.pendingSubs > 0 {
			state.pendingSubs--
		}
		if msg.Error != nil {
			if state != nil && state.pendingSubs == 0 && len(state.activeSubs) == 0 {
				return atlasFatalSessionError{
					err: fmt.Errorf("all atlas subscriptions failed (last error %d: %s)", msg.Error.Code, msg.Error.Message),
				}
			}
			log.Printf("atlas tps subscribe error %d: %s", msg.Error.Code, msg.Error.Message)
			return nil
		}
		var result struct {
			SubscriptionID string `json:"subscriptionId"`
		}
		if err := json.Unmarshal(msg.Result, &result); err == nil && result.SubscriptionID != "" && state != nil {
			state.activeSubs[result.SubscriptionID] = struct{}{}
		}
		if state != nil && state.pendingSubs == 0 && len(state.activeSubs) == 0 {
			return atlasFatalSessionError{
				err: errors.New("all atlas subscriptions completed without an active subscriptionId"),
			}
		}
		return nil
	}

	switch msg.Method {
	case "stream.closed":
		var closed struct {
			SubscriptionID string `json:"subscriptionId"`
			ReasonCode     int    `json:"reasonCode"`
			Message        string `json:"message"`
		}
		if err := json.Unmarshal(msg.Params, &closed); err != nil {
			return err
		}
		log.Printf("atlas tps subscription closed id=%s code=%d msg=%s", closed.SubscriptionID, closed.ReasonCode, closed.Message)
		if state != nil {
			delete(state.activeSubs, closed.SubscriptionID)
			if state.pendingSubs == 0 && len(state.activeSubs) == 0 {
				return atlasFatalSessionError{
					err: fmt.Errorf("all atlas subscriptions closed (last code %d: %s)", closed.ReasonCode, closed.Message),
				}
			}
		}
		return nil
	case "stream.order_book":
		var params struct {
			Snapshot bool `json:"snapshot"`
			Data     struct {
				UpdateID  string `json:"updateId"`
				Timestamp int64  `json:"timestamp"`
			} `json:"data"`
		}
		if err := json.Unmarshal(msg.Params, &params); err != nil {
			return err
		}
		updateID, err := strconv.ParseInt(params.Data.UpdateID, 10, 64)
		if err != nil {
			return fmt.Errorf("parse atlas updateId %q: %w", params.Data.UpdateID, err)
		}
		if params.Snapshot {
			c.recordSnapshot(params.Data.Timestamp, updateID)
			return nil
		}
		c.recordUpdate(params.Data.Timestamp, updateID)
	}
	return nil
}

// recordSnapshot advances the monotonic baseline to the highest observed snapshot
// updateId without counting deltas, so a stale cold-market snapshot arriving before
// an active market's snapshot at connect never attributes historical IDs to a bucket.
func (c *AtlasCollector) recordSnapshot(timestampMs, updateID int64) {
	if timestampMs <= 0 || updateID <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.hasLastUpdate || updateID > c.lastUpdateID {
		c.hasLastUpdate = true
		c.lastUpdateID = updateID
		if timestampMs > c.lastTimestampMs {
			c.lastTimestampMs = timestampMs
		}
	}
}

func (c *AtlasCollector) recordUpdate(timestampMs, updateID int64) {
	if timestampMs <= 0 || updateID <= 0 {
		return
	}

	var allocations []atlasMinuteAllocation

	c.mu.Lock()
	if !c.hasLastUpdate {
		c.hasLastUpdate = true
		c.lastUpdateID = updateID
		c.lastTimestampMs = timestampMs
		c.mu.Unlock()
		return
	}
	if updateID <= c.lastUpdateID {
		// Staggered market publishers can deliver slightly older updateIds out of order.
		// Only treat a lower updateId as a sequence reset once server time advances well
		// past the last observed timestamp.
		if updateID < c.lastUpdateID && timestampMs-c.lastTimestampMs >= atlasResetDetectWindow.Milliseconds() {
			prevID := c.lastUpdateID
			prevTs := c.lastTimestampMs
			dropTimes := c.rebaselineLocked(prevTs, timestampMs, updateID)
			c.mu.Unlock()
			log.Printf("atlas tps sequence reset detected: prev=%d new=%d after %dms; re-baselined", prevID, updateID, timestampMs-prevTs)
			for _, t := range dropTimes {
				c.Aggregator.DropBucketAt(t)
			}
			return
		}
		c.mu.Unlock()
		return
	}

	effectiveTs := timestampMs
	if effectiveTs < c.lastTimestampMs {
		effectiveTs = c.lastTimestampMs
	}
	prevTs := c.lastTimestampMs
	delta := updateID - c.lastUpdateID
	elapsedMs := effectiveTs - prevTs

	if elapsedMs > atlasMaxInterpolatedGap.Milliseconds() {
		dropTimes := c.rebaselineLocked(prevTs, effectiveTs, updateID)
		c.mu.Unlock()
		log.Printf("atlas tps update gap %dms exceeded %s; re-baselined at updateId=%d", elapsedMs, atlasMaxInterpolatedGap, updateID)
		for _, t := range dropTimes {
			c.Aggregator.DropBucketAt(t)
		}
		return
	}

	maxAllowedDelta := atlasMaxSaneDelta(elapsedMs)
	if delta > maxAllowedDelta {
		dropTimes := c.rebaselineLocked(prevTs, effectiveTs, updateID)
		c.mu.Unlock()
		log.Printf("atlas tps update jump delta=%d in %dms exceeded sanity cap %d; re-baselined at updateId=%d", delta, elapsedMs, maxAllowedDelta, updateID)
		for _, t := range dropTimes {
			c.Aggregator.DropBucketAt(t)
		}
		return
	}

	c.lastUpdateID = updateID
	c.lastTimestampMs = effectiveTs
	rawAllocations := splitDeltaAcrossMinutes(prevTs, effectiveTs, delta)
	ignoreThrough := c.ignoreThroughBucket
	c.mu.Unlock()

	for _, alloc := range rawAllocations {
		if alloc.count <= 0 || alloc.bucketUnix <= ignoreThrough {
			continue
		}
		allocations = append(allocations, alloc)
	}
	for _, alloc := range allocations {
		c.Aggregator.AddTxCount(alloc.bucketUnix*1000, alloc.count)
	}
}

func (c *AtlasCollector) rebaselineLocked(prevTsMs, newTsMs, newUpdateID int64) []time.Time {
	curBucket := floorUnix(newTsMs/1000, 60)
	if curBucket > c.ignoreThroughBucket {
		c.ignoreThroughBucket = curBucket
	}
	c.lastUpdateID = newUpdateID
	c.lastTimestampMs = newTsMs

	newTime := time.UnixMilli(newTsMs).UTC()
	dropTimes := []time.Time{newTime}
	if prevTsMs > 0 {
		dropTimes = append(dropTimes, time.UnixMilli(prevTsMs).UTC())
	}
	return dropTimes
}

func atlasMaxSaneDelta(elapsedMs int64) int64 {
	windowMs := max(elapsedMs, 1000)
	return (windowMs * atlasMaxSaneInputsPerSecond) / 1000
}

// splitDeltaAcrossMinutes distributes an updateId delta across all UTC minute buckets
// spanned by [startMs, endMs] proportionally to elapsed milliseconds in each bucket.
// Short gaps up to atlasMaxInterpolatedGap (2m) are therefore spread evenly across the
// spanned minutes while conserving the exact integer delta; longer gaps re-baseline.
func splitDeltaAcrossMinutes(startMs, endMs, delta int64) []atlasMinuteAllocation {
	if delta <= 0 {
		return nil
	}
	startBucket := floorUnix(startMs/1000, 60)
	endBucket := floorUnix(endMs/1000, 60)
	if startBucket == endBucket || endMs <= startMs {
		return []atlasMinuteAllocation{{bucketUnix: endBucket, count: delta}}
	}

	totalMs := endMs - startMs
	remainingMs := totalMs
	remainingDelta := delta
	allocations := make([]atlasMinuteAllocation, 0, int((endBucket-startBucket)/60)+1)
	for bucket := startBucket; bucket <= endBucket; bucket += 60 {
		if bucket == endBucket || remainingMs <= 0 {
			if remainingDelta > 0 {
				allocations = append(allocations, atlasMinuteAllocation{
					bucketUnix: bucket,
					count:      remainingDelta,
				})
			}
			break
		}
		winStart := max(startMs, bucket*1000)
		winEnd := min(endMs, (bucket+60)*1000)
		overlap := winEnd - winStart
		if overlap <= 0 {
			continue
		}
		share := int64(math.Round(float64(remainingDelta) * float64(overlap) / float64(remainingMs)))
		if share < 0 {
			share = 0
		}
		if share > remainingDelta {
			share = remainingDelta
		}
		if share > 0 {
			allocations = append(allocations, atlasMinuteAllocation{
				bucketUnix: bucket,
				count:      share,
			})
		}
		remainingDelta -= share
		remainingMs -= overlap
	}
	return allocations
}
