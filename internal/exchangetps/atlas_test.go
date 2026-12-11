package exchangetps

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestAtlasCollectorParsesOrderBookUpdateIDsAndSkipsStaleFrames(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "exchange_tps.db")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	collector := &AtlasCollector{
		Aggregator: NewAggregator("atlas", time.Minute),
	}
	base := time.Unix(1_778_391_960, 0).UTC().Truncate(time.Minute)

	frames := []string{
		// First frame establishes baseline (adds 0).
		`{"jsonrpc":"2.0","method":"stream.order_book","params":{"subscriptionId":"sub_1","seq":"1","snapshot":true,"data":{"marketId":4294967297,"symbol":"BTCUSDT-PERP","updateId":"1000","bids":[],"asks":[],"timestamp":` + formatInt64(base.Add(1*time.Second).UnixMilli()) + `}}}`,
		// Normal advance: +25
		`{"jsonrpc":"2.0","method":"stream.order_book","params":{"subscriptionId":"sub_1","seq":"2","snapshot":false,"data":{"marketId":4294967297,"symbol":"BTCUSDT-PERP","prevUpdateId":"1000","updateId":"1025","bids":[],"asks":[],"timestamp":` + formatInt64(base.Add(2*time.Second).UnixMilli()) + `}}}`,
		// Duplicate updateId from another market: ignored (+0).
		`{"jsonrpc":"2.0","method":"stream.order_book","params":{"subscriptionId":"sub_2","seq":"2","snapshot":false,"data":{"marketId":4294967298,"symbol":"ETHUSDT-PERP","prevUpdateId":"1000","updateId":"1025","bids":[],"asks":[],"timestamp":` + formatInt64(base.Add(2*time.Second).UnixMilli()) + `}}}`,
		// Out-of-order older updateId from another market: ignored (+0).
		`{"jsonrpc":"2.0","method":"stream.order_book","params":{"subscriptionId":"sub_3","seq":"2","snapshot":false,"data":{"marketId":4294967299,"symbol":"SOLUSDT-PERP","prevUpdateId":"990","updateId":"1010","bids":[],"asks":[],"timestamp":` + formatInt64(base.Add(1500*time.Millisecond).UnixMilli()) + `}}}`,
		// Advance with slight backward timestamp jitter: +15 -> total 40.
		`{"jsonrpc":"2.0","method":"stream.order_book","params":{"subscriptionId":"sub_2","seq":"3","snapshot":false,"data":{"marketId":4294967298,"symbol":"ETHUSDT-PERP","prevUpdateId":"1025","updateId":"1040","bids":[],"asks":[],"timestamp":` + formatInt64(base.Add(1900*time.Millisecond).UnixMilli()) + `}}}`,
	}
	for _, frame := range frames {
		if err := collector.handleMessage([]byte(frame), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := collector.Aggregator.Flush(ctx, store, true); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", exchangeTPSDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var txCount, blockCount int64
	if err := db.QueryRowContext(ctx, `
SELECT tx, blk
FROM tps_1m
JOIN venues ON venues.id = tps_1m.v
WHERE venues.code = 'atlas' AND tps_1m.t = ?
`, base.Unix()).Scan(&txCount, &blockCount); err != nil {
		t.Fatal(err)
	}
	if txCount != 40 || blockCount != 0 {
		t.Fatalf("unexpected atlas bucket counts: tx=%d blk=%d", txCount, blockCount)
	}
}

func TestAtlasCollectorSplitsAcrossMinuteBoundaryAndIgnoresSessionStartBucket(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "exchange_tps.db")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	base := time.Unix(1_778_391_960, 0).UTC().Truncate(time.Minute)
	nextMinute := base.Add(time.Minute)
	collector := &AtlasCollector{
		Aggregator:          NewAggregator("atlas", time.Minute),
		ignoreThroughBucket: base.Unix(),
	}

	// Baseline in session-start bucket, then advance inside session-start bucket (ignored),
	// then cross minute boundary symmetrically (500ms in base, 500ms in nextMinute, delta=20 -> 10 in nextMinute).
	collector.recordUpdate(base.Add(58*time.Second).UnixMilli(), 1000)
	collector.recordUpdate(base.Add(59*time.Second+500*time.Millisecond).UnixMilli(), 1050)
	collector.recordUpdate(nextMinute.Add(500*time.Millisecond).UnixMilli(), 1070)
	collector.recordUpdate(nextMinute.Add(10*time.Second).UnixMilli(), 1100)

	if err := collector.Aggregator.Flush(ctx, store, true); err != nil {
		t.Fatal(err)
	}

	series, err := store.RecentSeries(ctx, SeriesBucket1m, base.Add(-time.Second), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(series.Series) != 1 {
		t.Fatalf("rows = %d, want 1: %+v", len(series.Series), series.Series)
	}
	row := series.Series[0]
	if !row.BucketStart.Equal(nextMinute) || row.TxCount != 40 {
		t.Fatalf("unexpected row: %+v", row)
	}
}

func TestAtlasCollectorRebaselinesAfterLargeUpdateGap(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "exchange_tps.db")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	base := time.Unix(1_778_391_960, 0).UTC().Truncate(time.Minute)
	collector := &AtlasCollector{
		Aggregator: NewAggregator("atlas", time.Minute),
	}

	collector.recordUpdate(base.Add(1*time.Second).UnixMilli(), 1000)
	collector.recordUpdate(base.Add(2*time.Second).UnixMilli(), 1020)
	// 5-minute stall with +100,000 jump: must drop affected buckets and re-baseline rather than fabricate TPS.
	afterGap := base.Add(5 * time.Minute)
	collector.recordUpdate(afterGap.Add(5*time.Second).UnixMilli(), 101020)
	// Same bucket as afterGap is ignored; next full minute resumes cleanly.
	collector.recordUpdate(afterGap.Add(59*time.Second).UnixMilli(), 101100)
	nextClean := afterGap.Add(time.Minute)
	collector.recordUpdate(nextClean.Add(1*time.Second).UnixMilli(), 101120)  // 1s in afterGap (ignored), 1s in nextClean (+10)
	collector.recordUpdate(nextClean.Add(10*time.Second).UnixMilli(), 101170) // +50

	if err := collector.Aggregator.Flush(ctx, store, true); err != nil {
		t.Fatal(err)
	}

	series, err := store.RecentSeries(ctx, SeriesBucket1m, base.Add(-time.Second), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(series.Series) != 1 {
		t.Fatalf("rows = %d, want 1: %+v", len(series.Series), series.Series)
	}
	if !series.Series[0].BucketStart.Equal(nextClean) || series.Series[0].TxCount != 60 {
		t.Fatalf("unexpected row after gap: %+v", series.Series[0])
	}
}

func TestAtlasFetchActiveMarketsSortsByTradeCountAndCaps(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s, want POST", r.Method)
		}
		var req struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Method != "atlas.getTickers" {
			t.Fatalf("method = %q, want atlas.getTickers", req.Method)
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[
			{"marketId":10,"symbol":"A","tradeCount24h":5},
			{"marketId":30,"symbol":"C","tradeCount24h":500},
			{"marketId":20,"symbol":"B","tradeCount24h":50},
			{"marketId":30,"symbol":"C","tradeCount24h":500}
		]}`))
	}))
	defer server.Close()

	collector := &AtlasCollector{HTTPClient: server.Client()}
	ids, err := collector.fetchActiveMarkets(context.Background(), server.URL, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != 30 || ids[1] != 20 {
		t.Fatalf("ids = %v, want [30 20]", ids)
	}
}

func TestAtlasCollectorRunEndToEndWithMockServer(t *testing.T) {
	rpcServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[
			{"marketId":4294967297,"symbol":"BTCUSDT-PERP","tradeCount24h":100}
		]}`))
	}))
	defer rpcServer.Close()

	upgrader := websocket.Upgrader{}
	subscribed := make(chan int64, 1)
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		var subReq struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Stream   string `json:"stream"`
				MarketID int64  `json:"marketId"`
			} `json:"params"`
		}
		if err := conn.ReadJSON(&subReq); err != nil {
			return
		}
		if subReq.Method == "atlas.subscribe" && subReq.Params.Stream == "order_book" {
			subscribed <- subReq.Params.MarketID
		}
		_ = conn.WriteJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      subReq.ID,
			"result":  map[string]any{"subscriptionId": "sub_1", "snapshotSupported": true},
		})
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer wsServer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	path := filepath.Join(t.TempDir(), "exchange_tps.db")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	collector, err := NewCollector("atlas", RunnerConfig{
		AtlasWSURL:        "ws" + strings.TrimPrefix(wsServer.URL, "http"),
		AtlasMarketRPCURL: rpcServer.URL,
		FlushInterval:     50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = collector.Run(ctx, store)

	select {
	case marketID := <-subscribed:
		if marketID != 4294967297 {
			t.Fatalf("subscribed marketId = %d, want 4294967297", marketID)
		}
	default:
		t.Fatal("expected atlas.subscribe for order_book")
	}

	sources, err := store.SourceRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 || sources[0].Venue != "atlas" || sources[0].Quality != "stream-derived" {
		t.Fatalf("unexpected sources: %+v", sources)
	}
}

func TestSplitDeltaAcrossMinutesConservesTotal(t *testing.T) {
	base := int64(1_778_391_960) // aligned to 60s
	cases := []struct {
		name    string
		startMs int64
		endMs   int64
		delta   int64
		want    []atlasMinuteAllocation
	}{
		{
			name:    "exact minute boundary",
			startMs: base*1000 + 59_500,
			endMs:   (base + 60) * 1000,
			delta:   10,
			want:    []atlasMinuteAllocation{{bucketUnix: base, count: 10}},
		},
		{
			name:    "three spanned minutes",
			startMs: base*1000 + 59_000,
			endMs:   (base+120)*1000 + 1_000,
			delta:   620,
			want: []atlasMinuteAllocation{
				{bucketUnix: base, count: 10},
				{bucketUnix: base + 60, count: 600},
				{bucketUnix: base + 120, count: 10},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := splitDeltaAcrossMinutes(tc.startMs, tc.endMs, tc.delta)
			if len(got) != len(tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			var sum int64
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("got[%d] = %+v, want %+v", i, got[i], tc.want[i])
				}
				sum += got[i].count
			}
			if sum != tc.delta {
				t.Fatalf("sum = %d, want %d", sum, tc.delta)
			}
		})
	}
}

func TestAtlasHandleMessageFailsSessionWhenAllSubscriptionsClose(t *testing.T) {
	collector := &AtlasCollector{Aggregator: NewAggregator("atlas", time.Minute)}
	state := &atlasSessionState{
		pendingSubs: 1,
		activeSubs:  make(map[string]struct{}),
	}
	if err := collector.handleMessage([]byte(`{"jsonrpc":"2.0","id":1,"result":{"subscriptionId":"sub_1"}}`), state); err != nil {
		t.Fatal(err)
	}
	err := collector.handleMessage([]byte(`{"jsonrpc":"2.0","method":"stream.closed","params":{"subscriptionId":"sub_1","reasonCode":-20006,"message":"slow consumer"}}`), state)
	if err == nil {
		t.Fatal("expected fatal session error when all subscriptions closed")
	}
}

func TestAtlasCollectorRebaselinesOnSequenceReset(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "exchange_tps.db")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	base := time.Unix(1_778_391_960, 0).UTC().Truncate(time.Minute)
	collector := &AtlasCollector{
		Aggregator: NewAggregator("atlas", time.Minute),
	}

	collector.recordUpdate(base.Add(1*time.Second).UnixMilli(), 10_000)
	collector.recordUpdate(base.Add(2*time.Second).UnixMilli(), 10_050)
	// Normal cross-market out-of-order jitter (< 2s): ignored, does not reset.
	collector.recordUpdate(base.Add(2100*time.Millisecond).UnixMilli(), 10_040)
	// True sequence reset (>= 2s later with lower updateId): re-baseline and drop partial base bucket.
	collector.recordUpdate(base.Add(5*time.Second).UnixMilli(), 10)
	// Subsequent updates in base are ignored; next full minute resumes cleanly.
	collector.recordUpdate(base.Add(59*time.Second).UnixMilli(), 80)
	nextMin := base.Add(time.Minute)
	collector.recordUpdate(nextMin.Add(1*time.Second).UnixMilli(), 100)  // 1s in base (ignored), 1s in nextMin (+10)
	collector.recordUpdate(nextMin.Add(10*time.Second).UnixMilli(), 145) // +45

	if err := collector.Aggregator.Flush(ctx, store, true); err != nil {
		t.Fatal(err)
	}

	series, err := store.RecentSeries(ctx, SeriesBucket1m, base.Add(-time.Second), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(series.Series) != 1 {
		t.Fatalf("rows = %d, want 1: %+v", len(series.Series), series.Series)
	}
	if !series.Series[0].BucketStart.Equal(nextMin) || series.Series[0].TxCount != 55 {
		t.Fatalf("unexpected row after sequence reset: %+v", series.Series[0])
	}
}

func TestAtlasCollectorRebaselinesOnForwardJumpExceedingRateCap(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "exchange_tps.db")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	base := time.Unix(1_778_391_960, 0).UTC().Truncate(time.Minute)
	collector := &AtlasCollector{
		Aggregator: NewAggregator("atlas", time.Minute),
	}

	collector.recordUpdate(base.Add(1*time.Second).UnixMilli(), 1_000)
	collector.recordUpdate(base.Add(57*time.Second).UnixMilli(), 1_050)
	// Wide jump (+25,000 in 1s, over 10k/s cap): rejected by rate cap, re-baseline and drop base even within last 5s.
	collector.recordUpdate(base.Add(58*time.Second).UnixMilli(), 26_050)
	collector.recordUpdate(base.Add(59*time.Second).UnixMilli(), 26_200)
	nextMin := base.Add(time.Minute)
	collector.recordUpdate(nextMin.Add(1*time.Second).UnixMilli(), 26_240)  // +20 in nextMin
	collector.recordUpdate(nextMin.Add(10*time.Second).UnixMilli(), 26_300) // +60

	if err := collector.Aggregator.Flush(ctx, store, true); err != nil {
		t.Fatal(err)
	}

	series, err := store.RecentSeries(ctx, SeriesBucket1m, base.Add(-time.Second), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(series.Series) != 1 {
		t.Fatalf("rows = %d, want 1: %+v", len(series.Series), series.Series)
	}
	if !series.Series[0].BucketStart.Equal(nextMin) || series.Series[0].TxCount != 80 {
		t.Fatalf("unexpected row after rate-cap jump: %+v", series.Series[0])
	}
}

func TestAtlasCollectorStaleSnapshotAtConnectDoesNotCountDelta(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "exchange_tps.db")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	base := time.Unix(1_778_391_960, 0).UTC().Truncate(time.Minute)
	nextMin := base.Add(time.Minute)
	collector := &AtlasCollector{
		Aggregator:          NewAggregator("atlas", time.Minute),
		ignoreThroughBucket: base.Unix(),
	}

	// Cold market snapshot from 90s earlier arrives first, followed by active market snapshot
	// right after the minute boundary, followed by another cold snapshot out of order, then real deltas.
	frames := []string{
		`{"jsonrpc":"2.0","method":"stream.order_book","params":{"subscriptionId":"sub_cold","seq":"1","snapshot":true,"data":{"marketId":4294967323,"symbol":"ANTUSDT-PERP","updateId":"1000","bids":[],"asks":[],"timestamp":` + formatInt64(base.Add(-30*time.Second).UnixMilli()) + `}}}`,
		`{"jsonrpc":"2.0","method":"stream.order_book","params":{"subscriptionId":"sub_btc","seq":"1","snapshot":true,"data":{"marketId":4294967297,"symbol":"BTCUSDT-PERP","updateId":"19000","bids":[],"asks":[],"timestamp":` + formatInt64(nextMin.Add(100*time.Millisecond).UnixMilli()) + `}}}`,
		`{"jsonrpc":"2.0","method":"stream.order_book","params":{"subscriptionId":"sub_cold2","seq":"1","snapshot":true,"data":{"marketId":4294967321,"symbol":"DRAMUSDT-PERP","updateId":"5000","bids":[],"asks":[],"timestamp":` + formatInt64(base.Add(-10*time.Second).UnixMilli()) + `}}}`,
		`{"jsonrpc":"2.0","method":"stream.order_book","params":{"subscriptionId":"sub_btc","seq":"2","snapshot":false,"data":{"marketId":4294967297,"symbol":"BTCUSDT-PERP","prevUpdateId":"19000","updateId":"19050","bids":[],"asks":[],"timestamp":` + formatInt64(nextMin.Add(500*time.Millisecond).UnixMilli()) + `}}}`,
	}
	for _, frame := range frames {
		if err := collector.handleMessage([]byte(frame), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := collector.Aggregator.Flush(ctx, store, true); err != nil {
		t.Fatal(err)
	}

	series, err := store.RecentSeries(ctx, SeriesBucket1m, base.Add(-2*time.Minute), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(series.Series) != 1 {
		t.Fatalf("rows = %d, want 1: %+v", len(series.Series), series.Series)
	}
	if !series.Series[0].BucketStart.Equal(nextMin) || series.Series[0].TxCount != 50 {
		t.Fatalf("unexpected row after stale snapshots: %+v", series.Series[0])
	}
}

func TestAtlasCollectorDoesNotFlushIncompleteBucketDuringStall(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "exchange_tps.db")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	m0 := time.Unix(1_778_391_960, 0).UTC().Truncate(time.Minute)
	m1 := m0.Add(time.Minute)
	collector := &AtlasCollector{
		Aggregator: NewAggregator("atlas", time.Minute),
	}

	// Complete m0, then record only 20s of m1 before stalling.
	collector.recordUpdate(m0.Add(1*time.Second).UnixMilli(), 1000)
	collector.recordUpdate(m0.Add(59*time.Second).UnixMilli(), 1100)
	collector.recordUpdate(m1.Add(1*time.Second).UnixMilli(), 1120)  // +10 to m0, +10 to m1
	collector.recordUpdate(m1.Add(20*time.Second).UnixMilli(), 1160) // +40 to m1

	// Flush while stalled: m0 is complete (streamTime is m1+20s) and flushes,
	// while incomplete m1 must remain pending despite wall-clock being past m1.
	if err := collector.flush(ctx, store); err != nil {
		t.Fatal(err)
	}

	// Stream resumes after a 3-minute stall (>2m): incomplete m1 is dropped before ever being flushed.
	m4 := m1.Add(3 * time.Minute)
	collector.recordUpdate(m4.Add(10*time.Second).UnixMilli(), 50_000)
	if err := collector.flush(ctx, store); err != nil {
		t.Fatal(err)
	}

	series, err := store.RecentSeries(ctx, SeriesBucket1m, m0.Add(-time.Second), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(series.Series) != 1 {
		t.Fatalf("rows = %d, want only complete m0: %+v", len(series.Series), series.Series)
	}
	if !series.Series[0].BucketStart.Equal(m0) || series.Series[0].TxCount != 110 {
		t.Fatalf("unexpected row: %+v", series.Series[0])
	}
}

func formatInt64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
