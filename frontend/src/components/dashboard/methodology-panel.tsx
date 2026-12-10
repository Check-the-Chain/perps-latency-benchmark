const METHODOLOGIES = [
  {
    key: "hyperliquid",
    venue: "Hyperliquid",
    text: "Post-only BTC order. Confirm latency is measured from completed order-submit write to the matching private account-feed order update. The synchronous exchange response is shown on hover.",
  },
  {
    key: "lighter",
    venue: "Lighter",
    text: "Post-only BTC order using the maker-only API key. Confirm latency is measured from completed sendTx write to the matching private account order/trade WebSocket event for the client order index. The sendTx queue ack is shown on hover.",
  },
  {
    key: "extended",
    venue: "Extended",
    text: "Post-only BTC order. Confirm latency is measured from completed order-submit write to the matching private account order/trade WebSocket event for the external order ID. Batch view labels documented native batch separately from manual fanout.",
  },
  {
    key: "nado",
    venue: "Nado",
    text: "Post-only BTC-PERP order. Single-order submit uses Gateway WebSocket and private subscription confirmation. Batch view uses manual fanout over concurrent place_order executes because no native multi-place endpoint is documented.",
  },
  {
    key: "aster",
    venue: "Aster",
    text: "Post-only BTCUSDT order using GTX time-in-force. Confirm latency is measured from completed order-submit write to the matching user data stream ORDER_TRADE_UPDATE event for the client order ID. The HTTP submit response is shown on hover.",
  },
  {
    key: "atlas",
    venue: "ATLAS",
    text: "Post-only and market IOC BTCUSDT-PERP orders. Single-order submits use the persistent sequencer WebSocket and private account-feed stream.orders confirmation. Batch view uses manual fanout over concurrent HTTPS sequencer requests across increasing nonce channels.",
  },
] as const

const OPTIONAL_METHODOLOGIES: ReadonlyArray<{
  key: string
  venue: string
  text: string
}> = []

export function MethodologyPanel({
  visibleVenues = [],
}: {
  visibleVenues?: ReadonlyArray<string>
}) {
  const visibleSet = new Set(visibleVenues.map((venue) => venue.toLowerCase()))
  const items = [
    ...METHODOLOGIES,
    ...OPTIONAL_METHODOLOGIES.filter((item) => visibleSet.has(item.key)),
  ]
  const gridClass =
    items.length > 5
      ? "grid gap-px bg-border/60 md:grid-cols-3 lg:grid-cols-6"
      : "grid gap-px bg-border/60 md:grid-cols-5"

  return (
    <section className="rounded-sm border border-border/80 bg-surface-1">
      <div className="border-b border-border/80 px-3 py-2">
        <h2 className="font-sans text-sm font-semibold">Methodology</h2>
      </div>
      <div className={gridClass}>
        {items.map((item) => (
          <div key={item.venue} className="bg-surface-1 p-3">
            <div className="text-[10px] uppercase text-muted-foreground">
              {item.venue}
            </div>
            <p className="mt-2 text-[11px] leading-5 text-foreground">
              {item.text}
            </p>
          </div>
        ))}
      </div>
    </section>
  )
}
