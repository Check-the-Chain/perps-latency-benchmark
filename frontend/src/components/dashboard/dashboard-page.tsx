"use client"

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { LogOut, RefreshCw } from "lucide-react"
import { useCallback, useEffect, useMemo, useState } from "react"

import {
  DEFAULT_SUMMARY_WINDOW,
  PUBLIC_WINDOW_OPTIONS,
  PUBLIC_SUMMARY_WINDOW_OPTIONS,
  SUMMARY_WINDOW_OPTIONS,
  WINDOW_OPTIONS,
  advancedAuthSessionQueryOptions,
  appendPreviewParam,
  DEFAULT_WINDOW,
  exchangeTPSQueryOptions,
  healthQueryOptions,
  isLongChartWindow,
  isPublicSummaryWindowOption,
  isPublicWindowOption,
  latencySeriesQueryOptions,
  latestQueryOptions,
  loginAdvanced,
  logoutAdvanced,
  parsePreviewSearchParam,
  takerCostSeriesQueryOptions,
  type SamplesResponse,
  type Sample,
  type SummaryWindowOption,
  type SummaryRow,
} from "@/api/bench"
import {
  LatencyTimeseriesChart,
  type LatencyScaleMode,
} from "@/components/charts/latency-timeseries-chart"
import {
  DashboardFilterBar,
  type DashboardFilters,
} from "@/components/dashboard/filters"
import { ExchangeTPSPanel } from "@/components/dashboard/exchange-tps-panel"
import { InfrastructurePanel } from "@/components/dashboard/infrastructure-panel"
import { LatencyTable } from "@/components/dashboard/latency-table"
import { MethodologyPanel } from "@/components/dashboard/methodology-panel"
import { MetricCard } from "@/components/dashboard/metric-card"
import { StatusPill } from "@/components/dashboard/status-pill"
import { TakerCostPanel } from "@/components/dashboard/taker-cost-panel"
import {
  VenueName,
  formatVenueLabel,
} from "@/components/dashboard/venue-logo"
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog"
import {
  formatCount,
  formatLatency,
  formatTime,
} from "@/lib/format"
import {
  cancelSampleMs,
  confirmP50,
  confirmP95,
  confirmSampleMs,
} from "@/lib/latency-metric"

const HIDDEN_FRONTEND_VENUES = new Set(["edgex"])
const DEFAULT_UNSELECTED_VENUES = ["aster", "extended"] as const
const GITHUB_URL = "https://github.com/Check-the-Chain/perps-latency-benchmark"
type CancelChartScenario = "single" | "batch"

const NAV_ITEMS = [
  { href: "#summary", label: "Summary" },
  { href: "#results", label: "Results" },
  { href: "#post-only", label: "Post-only" },
  { href: "#batch-post-only", label: "Batch" },
  { href: "#cancel", label: "Cancel" },
  { href: "#transactions-per-second", label: "TPS" },
  { href: "#taker", label: "Taker" },
  { href: "#costs", label: "Costs" },
  { href: "#infrastructure", label: "Infra" },
  { href: "#methodology", label: "Methodology" },
] as const

export function DashboardPage({ preview }: { preview?: string } = {}) {
  const normalizedPreview = parsePreviewSearchParam(preview)
  const [filters, setFilters] = useState<DashboardFilters>({
    subtractNetworkFloor: false,
    unselectedVenues: [...DEFAULT_UNSELECTED_VENUES],
    window: DEFAULT_WINDOW,
  })
  const [chartScale, setChartScale] = useState<LatencyScaleMode>("log")
  const [cancelChartScenario, setCancelChartScenario] =
    useState<CancelChartScenario>("single")
  const [summaryWindow, setSummaryWindow] =
    useState<SummaryWindowOption>(DEFAULT_SUMMARY_WINDOW)

  const queryClient = useQueryClient()
  const health = useQuery(healthQueryOptions())
  const advancedAuth = useQuery(advancedAuthSessionQueryOptions())
  const isAdvancedAuthenticated = advancedAuth.data?.authenticated === true
  const longChartWindow = isLongChartWindow(filters.window)
  const latest = useQuery(latestQueryOptions(summaryWindow, normalizedPreview))
  const latencySeries = useQuery(
    latencySeriesQueryOptions(filters.window, normalizedPreview)
  )
  const takerCostSeries = useQuery(
    takerCostSeriesQueryOptions(filters.window, normalizedPreview)
  )
  const exchangeTPS = useQuery(
    exchangeTPSQueryOptions(filters.window, undefined, normalizedPreview)
  )
  const isLatestLoading = latest.isLoading && !latest.data
  const isLatencySeriesLoading = latencySeries.isLoading && !latencySeries.data
  const isTakerCostSeriesLoading =
    takerCostSeries.isLoading && !takerCostSeries.data
  const isExchangeTPSLoading = exchangeTPS.isLoading && !exchangeTPS.data
  const measurements = latencySeries.data?.samples ?? []
  const costMeasurements = takerCostSeries.data?.samples ?? []
  const visibleMeasurements = useMemo(
    () => measurements.filter((sample) => isVisibleVenue(sample.venue)),
    [measurements]
  )
  const visibleSummaries = useMemo(
    () =>
      (latest.data?.summaries ?? []).filter((row) => isVisibleVenue(row.venue)),
    [latest.data?.summaries]
  )
  const postOnlySourceSamples = useMemo(
    () =>
      visibleMeasurements.filter(
        (sample) =>
          sample.scenario !== "batch" && isPostOnlyOrder(sample.order_type)
      ),
    [visibleMeasurements]
  )
  const batchPostOnlySourceSamples = useMemo(
    () =>
      visibleMeasurements.filter(
        (sample) =>
          sample.scenario === "batch" && isPostOnlyOrder(sample.order_type)
      ),
    [visibleMeasurements]
  )
  const takerSourceSamples = useMemo(
    () => visibleMeasurements.filter((sample) => isTakerOrder(sample.order_type)),
    [visibleMeasurements]
  )
  const visibleCostMeasurements = useMemo(
    () => costMeasurements.filter((sample) => isVisibleVenue(sample.venue)),
    [costMeasurements]
  )
  const filteredSummaries = useMemo(
    () => filterSummaries(visibleSummaries, filters),
    [filters, visibleSummaries]
  )
  const postOnlySamples = useMemo(
    () => filterSamples(postOnlySourceSamples, filters),
    [filters, postOnlySourceSamples]
  )
  const batchPostOnlySamples = useMemo(
    () => filterSamples(batchPostOnlySourceSamples, filters),
    [batchPostOnlySourceSamples, filters]
  )
  const takerSamples = useMemo(
    () => filterSamples(takerSourceSamples, filters),
    [filters, takerSourceSamples]
  )
  const takerCostSamples = useMemo(
    () => filterSamples(visibleCostMeasurements, filters),
    [filters, visibleCostMeasurements]
  )
  const exchangeTPSRows = useMemo(
    () =>
      (exchangeTPS.data?.series ?? []).filter(
        (row) =>
          isVisibleVenue(row.venue) &&
          matchesVenue(filters.unselectedVenues, row.venue)
      ),
    [exchangeTPS.data?.series, filters.unselectedVenues]
  )
  const exchangeTPSVenues = useMemo(
    () =>
      uniqueSorted(
        (exchangeTPS.data?.sources ?? [])
          .map((source) => source.venue)
          .filter(isVisibleVenue)
      ),
    [exchangeTPS.data?.sources]
  )
  const cancelSamples =
    cancelChartScenario === "batch" ? batchPostOnlySamples : postOnlySamples
  const confirmationValueForSample = useMemo(
    () => (sample: Sample) =>
      confirmSampleMs(sample, filters.subtractNetworkFloor),
    [filters.subtractNetworkFloor]
  )
  const cancelValueForSample = useMemo(
    () => (sample: Sample) =>
      cancelSampleMs(sample, filters.subtractNetworkFloor),
    [filters.subtractNetworkFloor]
  )
  const postOnlyVenues = useMemo(
    () => venuesForSamples(postOnlySourceSamples),
    [postOnlySourceSamples]
  )
  const batchPostOnlyVenues = useMemo(
    () => venuesForSamples(batchPostOnlySourceSamples),
    [batchPostOnlySourceSamples]
  )
  const takerVenues = useMemo(
    () => venuesForSamples(takerSourceSamples),
    [takerSourceSamples]
  )
  const cancelVenues =
    cancelChartScenario === "batch" ? batchPostOnlyVenues : postOnlyVenues
  const stats = useMemo(
    () => getStats(filteredSummaries, filters.subtractNetworkFloor),
    [filteredSummaries, filters.subtractNetworkFloor]
  )
  const handleAdvancedSessionChange = () => {
    void queryClient.invalidateQueries({
      queryKey: ["bench-advanced-auth-session"],
    })
  }
  const windowOptions = isAdvancedAuthenticated
    ? WINDOW_OPTIONS
    : PUBLIC_WINDOW_OPTIONS
  const summaryWindowOptions = isAdvancedAuthenticated
    ? SUMMARY_WINDOW_OPTIONS
    : PUBLIC_SUMMARY_WINDOW_OPTIONS
  const exportWindowOptions = useMemo(
    () => windowOptions.map((window) => ({ label: window, value: window })),
    [windowOptions]
  )
  const visibleVenues = useMemo(
    () =>
      uniqueSorted([
        ...visibleSummaries.map((row) => row.venue),
        ...visibleMeasurements.map((sample) => sample.venue),
        ...visibleCostMeasurements.map((sample) => sample.venue),
      ]),
    [visibleCostMeasurements, visibleMeasurements, visibleSummaries]
  )
  const previewBadgeLabel = useMemo(() => {
    if (!normalizedPreview) {
      return null
    }
    const requested = normalizedPreview.split(",")
    if (requested.includes("all")) {
      return "Preview mode"
    }
    const visibleSet = new Set(visibleVenues.map((venue) => venue.toLowerCase()))
    const matched = requested.filter((venue) => visibleSet.has(venue))
    if (matched.length === 0) {
      return null
    }
    return `Preview: ${matched.map(formatVenueLabel).join(", ")}`
  }, [normalizedPreview, visibleVenues])
  const loadLatencyExportSamples = useCallback(
    async (window: string) => {
      const data = await fetchDashboardJSON<SamplesResponse>(
        appendPreviewParam(
          `/api/bench/latency-series?window=${window}&limit=100000`,
          normalizedPreview
        )
      )
      return data.samples.filter((sample) => isVisibleVenue(sample.venue))
    },
    [normalizedPreview]
  )
  const loadPostOnlyExportSamples = useCallback(
    async (window: string) =>
      filterSamples(
        (await loadLatencyExportSamples(window)).filter(
          (sample) =>
            sample.scenario !== "batch" && isPostOnlyOrder(sample.order_type)
        ),
        filters
      ),
    [filters, loadLatencyExportSamples]
  )
  const loadBatchPostOnlyExportSamples = useCallback(
    async (window: string) =>
      filterSamples(
        (await loadLatencyExportSamples(window)).filter(
          (sample) =>
            sample.scenario === "batch" && isPostOnlyOrder(sample.order_type)
        ),
        filters
      ),
    [filters, loadLatencyExportSamples]
  )
  const loadTakerExportSamples = useCallback(
    async (window: string) =>
      filterSamples(
        (await loadLatencyExportSamples(window)).filter((sample) =>
          isTakerOrder(sample.order_type)
        ),
        filters
      ),
    [filters, loadLatencyExportSamples]
  )
  const loadCancelExportSamples = useCallback(
    (window: string) =>
      cancelChartScenario === "batch"
        ? loadBatchPostOnlyExportSamples(window)
        : loadPostOnlyExportSamples(window),
    [cancelChartScenario, loadBatchPostOnlyExportSamples, loadPostOnlyExportSamples]
  )
  const loadTakerCostExportSamples = useCallback(
    async (window: string) => {
      const data = await fetchDashboardJSON<SamplesResponse>(
        appendPreviewParam(
          `/api/bench/taker-cost-series?window=${window}&limit=100000`,
          normalizedPreview
        )
      )
      return filterSamples(
        data.samples.filter((sample) => isVisibleVenue(sample.venue)),
        filters
      )
    },
    [filters, normalizedPreview]
  )

  useEffect(() => {
    if (!isAdvancedAuthenticated && !isPublicWindowOption(filters.window)) {
      setFilters((current) => ({ ...current, window: DEFAULT_WINDOW }))
    }
  }, [filters.window, isAdvancedAuthenticated])

  useEffect(() => {
    if (
      !isAdvancedAuthenticated &&
      !isPublicSummaryWindowOption(summaryWindow)
    ) {
      setSummaryWindow(DEFAULT_SUMMARY_WINDOW)
    }
  }, [isAdvancedAuthenticated, summaryWindow])

  return (
    <div className="space-y-3">
      <section
        id="summary"
        className="scroll-mt-16 rounded-sm border border-border/80 bg-surface-1 p-3"
      >
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h1 className="font-sans text-lg font-semibold">
              Live Benchmark Results
            </h1>
            <div className="mt-2 flex flex-wrap gap-2">
              <StatusPill>
                <span
                  className={`mr-1.5 size-1.5 rounded-full ${
                    health.isError ? "bg-loss" : "bg-profit"
                  }`}
                  aria-label={health.isError ? "Feed offline" : "Feed online"}
                />
                Updated {formatTime(latest.data?.updated_at)}
              </StatusPill>
              <StatusPill>
                {formatCount(stats.measurementCount)} measurements
              </StatusPill>
              {previewBadgeLabel ? (
                <StatusPill>{previewBadgeLabel}</StatusPill>
              ) : null}
            </div>
          </div>
          <div className="flex flex-wrap items-center justify-end gap-2">
            <AdvancedAuthControls
              authEnabled={advancedAuth.data?.enabled !== false}
              authenticated={isAdvancedAuthenticated}
              onSessionChange={handleAdvancedSessionChange}
            />
            <a
              href={GITHUB_URL}
              target="_blank"
              rel="noreferrer"
              aria-label="Open GitHub repository"
              title="Open GitHub repository"
              className="inline-flex h-8 w-8 items-center justify-center rounded-sm border border-border bg-surface-1 text-muted-foreground hover:bg-surface-2 hover:text-foreground"
            >
              <svg
                className="size-3.5"
                width="14"
                height="14"
                viewBox="0 0 24 24"
                fill="currentColor"
                aria-hidden
              >
                <path d="M12 0C5.37 0 0 5.5 0 12.28c0 5.43 3.44 10.03 8.2 11.66.6.11.82-.27.82-.59 0-.29-.01-1.26-.02-2.28-3.34.74-4.04-1.45-4.04-1.45-.55-1.42-1.34-1.8-1.34-1.8-1.09-.76.08-.74.08-.74 1.2.09 1.84 1.27 1.84 1.27 1.07 1.88 2.81 1.34 3.5 1.02.11-.79.42-1.34.76-1.64-2.67-.31-5.47-1.37-5.47-6.08 0-1.34.47-2.44 1.24-3.3-.13-.31-.54-1.56.12-3.25 0 0 1.01-.33 3.3 1.26a11.18 11.18 0 0 1 6.01 0c2.29-1.59 3.3-1.26 3.3-1.26.66 1.69.25 2.94.12 3.25.77.86 1.24 1.96 1.24 3.3 0 4.73-2.81 5.76-5.48 6.07.43.38.81 1.12.81 2.26 0 1.64-.01 2.96-.01 3.36 0 .33.21.71.82.59A12.27 12.27 0 0 0 24 12.28C24 5.5 18.63 0 12 0Z" />
              </svg>
            </a>
            <button
              type="button"
              onClick={() => {
                void latest.refetch()
                void latencySeries.refetch()
                void takerCostSeries.refetch()
                void exchangeTPS.refetch()
                void health.refetch()
              }}
              className="inline-flex h-8 items-center gap-2 rounded-sm border border-border bg-surface-1 px-2 text-[11px] text-foreground"
            >
              <RefreshCw className="size-3.5" aria-hidden />
              Refresh
            </button>
          </div>
        </div>
      </section>

      <DashboardNav />

      <section className="grid scroll-mt-16 gap-3 md:grid-cols-2">
        <MetricCard
          label="Best post-only p95"
          value={formatLatency(stats.fastestPostOnlyP95 ? confirmP95(stats.fastestPostOnlyP95, filters.subtractNetworkFloor) : undefined)}
          detail={formatWinnerDetail(stats.fastestPostOnlyP95, filters.subtractNetworkFloor, "p50")}
          tone="good"
        />
        <MetricCard
          label="Best taker p50"
          value={formatLatency(stats.fastestTakerP50 ? confirmP50(stats.fastestTakerP50, filters.subtractNetworkFloor) : undefined)}
          detail={formatWinnerDetail(stats.fastestTakerP50, filters.subtractNetworkFloor, "p95")}
          tone="good"
        />
      </section>

      <section id="results" className="scroll-mt-16">
        <LatencyTable
          headerActions={
            <SummaryWindowSelect
              onChange={setSummaryWindow}
              options={summaryWindowOptions}
              value={summaryWindow}
            />
          }
          isLoading={isLatestLoading}
          rows={filteredSummaries}
          subtractNetworkFloor={filters.subtractNetworkFloor}
        />
      </section>
      <section className="scroll-mt-16 rounded-sm border border-border/80 bg-surface-1 px-3 py-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-[11px] font-medium text-muted-foreground">
            Chart controls
          </span>
          <div className="flex flex-wrap items-center justify-end gap-2">
            <DashboardFilterBar
              filters={filters}
              label="Chart window"
              onChange={setFilters}
              windowOptions={windowOptions}
            />
          </div>
        </div>
      </section>
      <section id="post-only" className="scroll-mt-16">
        <LatencyTimeseriesChart
          title="Post-only Confirmation"
          description="How quickly a resting order is confirmed as placed."
          defaultExportWindow={filters.window}
          exportWindowOptions={exportWindowOptions}
          forceTrendOnly={longChartWindow}
          isLoading={isLatencySeriesLoading}
          loadExportSamples={loadPostOnlyExportSamples}
          samples={postOnlySamples}
          scaleMode={chartScale}
          selectedVenues={selectedVenueList(
            filters.unselectedVenues,
            postOnlyVenues
          )}
          showExports={isAdvancedAuthenticated}
          venues={postOnlyVenues}
          valueForSample={confirmationValueForSample}
          onScaleModeChange={setChartScale}
          onVenueSelectionChange={(venues) =>
            setFilters((current) => ({
              ...current,
              unselectedVenues: mergeChartVenueSelection(
                current.unselectedVenues,
                postOnlyVenues,
                venues
              ),
            }))
          }
        />
      </section>
      <section id="batch-post-only" className="scroll-mt-16">
        <LatencyTimeseriesChart
          title="Batch Post-only Confirmation"
          description="Five post-only orders per sample. Native batch venues are labeled separately from manual fanout venues that send concurrent single-order requests."
          defaultExportWindow={filters.window}
          exportWindowOptions={exportWindowOptions}
          forceTrendOnly={longChartWindow}
          isLoading={isLatencySeriesLoading}
          loadExportSamples={loadBatchPostOnlyExportSamples}
          samples={batchPostOnlySamples}
          scaleMode={chartScale}
          selectedVenues={selectedVenueList(
            filters.unselectedVenues,
            batchPostOnlyVenues
          )}
          showExports={isAdvancedAuthenticated}
          venues={batchPostOnlyVenues}
          valueForSample={confirmationValueForSample}
          onScaleModeChange={setChartScale}
          onVenueSelectionChange={(venues) =>
            setFilters((current) => ({
              ...current,
              unselectedVenues: mergeChartVenueSelection(
                current.unselectedVenues,
                batchPostOnlyVenues,
                venues
              ),
            }))
          }
        />
      </section>
      <section id="cancel" className="scroll-mt-16">
        <LatencyTimeseriesChart
          title="Cancel Confirmation"
          description={
            cancelChartScenario === "batch"
              ? "Five post-only cleanup cancels per sample, measured when every cancel is confirmed through the account feed."
              : "Post-only cleanup cancel latency, measured when the cancel is confirmed through the account feed."
          }
          defaultExportWindow={filters.window}
          emptyMessage="No account-feed cancel confirmation data is available for the selected filters."
          exportWindowOptions={exportWindowOptions}
          forceTrendOnly={longChartWindow}
          headerActions={
            <CancelScenarioToggle
              value={cancelChartScenario}
              onChange={setCancelChartScenario}
            />
          }
          isLoading={isLatencySeriesLoading}
          loadExportSamples={loadCancelExportSamples}
          samples={cancelSamples}
          scaleMode={chartScale}
          selectedVenues={selectedVenueList(
            filters.unselectedVenues,
            cancelVenues
          )}
          showExports={isAdvancedAuthenticated}
          venues={cancelVenues}
          valueForSample={cancelValueForSample}
          valueLabel="Cancel confirmation"
          onScaleModeChange={setChartScale}
          onVenueSelectionChange={(venues) =>
            setFilters((current) => ({
              ...current,
              unselectedVenues: mergeChartVenueSelection(
                current.unselectedVenues,
                cancelVenues,
                venues
              ),
            }))
          }
        />
      </section>
      <section id="transactions-per-second" className="scroll-mt-16">
        <ExchangeTPSPanel
          defaultExportWindow={filters.window}
          exportHrefForWindow={(window) => {
            const params = new URLSearchParams({ window })
            params.set(
              "venues",
              selectedVenueList(
                filters.unselectedVenues,
                exchangeTPSVenues
              ).join(",")
            )
            if (normalizedPreview) {
              params.set("preview", normalizedPreview)
            }
            return `/api/bench/exchange-tps-export?${params.toString()}`
          }}
          exportWindowOptions={exportWindowOptions}
          isLoading={isExchangeTPSLoading}
          scaleMode={chartScale}
          selectedVenues={selectedVenueList(
            filters.unselectedVenues,
            exchangeTPSVenues
          )}
          rows={exchangeTPSRows}
          venues={exchangeTPSVenues}
          showExports={isAdvancedAuthenticated}
          onScaleModeChange={setChartScale}
          onVenueSelectionChange={(venues) =>
            setFilters((current) => ({
              ...current,
              unselectedVenues: mergeChartVenueSelection(
                current.unselectedVenues,
                exchangeTPSVenues,
                venues
              ),
            }))
          }
        />
      </section>
      <section id="taker" className="scroll-mt-16">
        <LatencyTimeseriesChart
          title="Taker Confirmation"
          description="How quickly a marketable order is confirmed, adjusted for published venue delays."
          defaultExportWindow={filters.window}
          exportWindowOptions={exportWindowOptions}
          forceTrendOnly={longChartWindow}
          isLoading={isLatencySeriesLoading}
          loadExportSamples={loadTakerExportSamples}
          samples={takerSamples}
          scaleMode={chartScale}
          selectedVenues={selectedVenueList(
            filters.unselectedVenues,
            takerVenues
          )}
          showExports={isAdvancedAuthenticated}
          venues={takerVenues}
          valueForSample={confirmationValueForSample}
          onScaleModeChange={setChartScale}
          onVenueSelectionChange={(venues) =>
            setFilters((current) => ({
              ...current,
              unselectedVenues: mergeChartVenueSelection(
                current.unselectedVenues,
                takerVenues,
                venues
              ),
            }))
          }
        />
      </section>
      <section id="costs" className="scroll-mt-16">
        <TakerCostPanel
          defaultExportWindow={filters.window}
          exportWindowOptions={exportWindowOptions}
          isLoading={isTakerCostSeriesLoading}
          loadExportSamples={loadTakerCostExportSamples}
          samples={takerCostSamples}
          showExports={isAdvancedAuthenticated}
        />
      </section>
      <section id="infrastructure" className="scroll-mt-16">
        <InfrastructurePanel />
      </section>
      <section id="methodology" className="scroll-mt-16">
        <MethodologyPanel visibleVenues={visibleVenues} />
      </section>
    </div>
  )
}

function AdvancedAuthControls({
  authEnabled,
  authenticated,
  onSessionChange,
}: {
  authEnabled: boolean
  authenticated: boolean
  onSessionChange: () => void
}) {
  const [password, setPassword] = useState("")
  const [open, setOpen] = useState(false)
  const login = useMutation({
    mutationFn: loginAdvanced,
    onSuccess: () => {
      setPassword("")
      setOpen(false)
      onSessionChange()
    },
  })
  const logout = useMutation({
    mutationFn: logoutAdvanced,
    onSuccess: onSessionChange,
  })

  if (!authEnabled) {
    return null
  }

  if (!authenticated) {
    return (
      <Dialog
        open={open}
        onOpenChange={(nextOpen) => {
          setOpen(nextOpen)
          if (!nextOpen) {
            setPassword("")
            login.reset()
          }
        }}
      >
        <DialogTrigger asChild>
          <button
            type="button"
            className="inline-flex h-8 items-center gap-1 rounded-sm border border-border bg-surface-1 px-2 text-[11px] text-foreground hover:bg-surface-2"
          >
            Login
          </button>
        </DialogTrigger>
        <DialogContent>
          <form
            className="flex flex-col gap-4"
            onSubmit={(event) => {
              event.preventDefault()
              const trimmed = password.trim()
              if (trimmed) {
                login.mutate(trimmed)
              }
            }}
          >
            <DialogHeader>
              <DialogTitle>Login</DialogTitle>
            </DialogHeader>
            <div className="flex flex-col gap-1.5">
              <label
                htmlFor="advanced-password"
                className="text-[11px] font-medium text-foreground"
              >
                Password
              </label>
              <input
                id="advanced-password"
                type="password"
                value={password}
                onChange={(event) => {
                  setPassword(event.currentTarget.value)
                  if (login.isError) {
                    login.reset()
                  }
                }}
                className="h-9 rounded-sm border border-border bg-background px-2.5 text-[12px] text-foreground outline-none placeholder:text-muted-foreground focus-visible:border-primary focus-visible:ring-1 focus-visible:ring-primary"
                aria-invalid={login.isError || undefined}
                autoComplete="current-password"
                autoFocus
              />
              {login.isError ? (
                <p className="text-[11px] text-loss">Wrong password</p>
              ) : null}
            </div>
            <DialogFooter>
              <button
                type="submit"
                className="inline-flex h-8 items-center justify-center rounded-sm border border-primary bg-primary px-3 text-[11px] text-primary-foreground hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-60"
                disabled={login.isPending || !password.trim()}
              >
                {login.isPending ? "Logging in" : "Login"}
              </button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    )
  }

  return (
    <div className="flex h-8 items-center gap-1">
      <span className="text-[11px] font-medium text-foreground">Advanced</span>
      <button
        type="button"
        onClick={() => logout.mutate()}
        className="inline-flex h-8 items-center gap-1 rounded-sm border border-border bg-surface-1 px-2 text-[11px] text-muted-foreground hover:bg-surface-2 hover:text-foreground"
      >
        <LogOut className="size-3" aria-hidden />
        Log out
      </button>
    </div>
  )
}

function SummaryWindowSelect({
  onChange,
  options,
  value,
}: {
  onChange: (window: SummaryWindowOption) => void
  options: ReadonlyArray<SummaryWindowOption>
  value: SummaryWindowOption
}) {
  return (
    <label className="flex items-center gap-2 rounded-sm border border-border bg-surface-1 px-2 py-1.5 text-[11px] text-muted-foreground">
      <span>Summary period</span>
      <select
        value={value}
        onChange={(event) =>
          onChange(event.currentTarget.value as SummaryWindowOption)
        }
        className="bg-transparent text-foreground outline-none"
      >
        {options.map((option) => (
          <option key={option} value={option}>
            {option === "all" ? "All time" : option}
          </option>
        ))}
      </select>
    </label>
  )
}

function DashboardNav() {
  return (
    <nav
      aria-label="Dashboard sections"
      className="sticky top-0 z-20 overflow-x-auto rounded-sm border border-border/80 bg-background/95 px-2 py-2 backdrop-blur"
    >
      <div className="flex min-w-max items-center gap-1">
        {NAV_ITEMS.map((item) => (
          <a
            key={item.href}
            href={item.href}
            className="inline-flex h-7 items-center rounded-sm px-2.5 text-[11px] text-muted-foreground hover:bg-surface-2 hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary"
          >
            {item.label}
          </a>
        ))}
      </div>
    </nav>
  )
}

async function fetchDashboardJSON<T>(path: string): Promise<T> {
  const response = await fetch(path)
  if (!response.ok) {
    throw new Error(`Request failed: ${response.status}`)
  }
  return response.json() as Promise<T>
}

function filterSummaries(rows: Array<SummaryRow>, filters: DashboardFilters) {
  return rows.filter((row) => matchesVenue(filters.unselectedVenues, row.venue))
}

function filterSamples(samples: Array<Sample>, filters: DashboardFilters) {
  return samples.filter((sample) =>
    matchesVenue(filters.unselectedVenues, sample.venue)
  )
}

function getStats(rows: Array<SummaryRow>, subtractNetworkFloor: boolean) {
  const measurementCount = rows.reduce((sum, row) => sum + row.count, 0)
  const rankedRows = rows.filter(isRankableSummaryRow)
  const postOnlyRows = rankedRows.filter((row) => isPostOnlyOrder(row.order_type))
  const takerRows = rankedRows.filter((row) => isTakerOrder(row.order_type))

  return {
    fastestPostOnlyP95: minBy(postOnlyRows, (row) => confirmP95(row, subtractNetworkFloor) ?? Number.NaN),
    fastestTakerP50: minBy(takerRows, (row) => confirmP50(row, subtractNetworkFloor) ?? Number.NaN),
    measurementCount,
  }
}

function minBy<T>(items: Array<T>, score: (item: T) => number) {
  let best: T | null = null
  let bestScore = Number.POSITIVE_INFINITY

  for (const item of items) {
    const itemScore = score(item)
    if (Number.isFinite(itemScore) && itemScore < bestScore) {
      best = item
      bestScore = itemScore
    }
  }

  return best
}

function matchesVenue(unselectedVenues: ReadonlyArray<string>, value: string) {
  return !unselectedVenues.includes(value.toLowerCase())
}

function selectedVenueList(
  unselectedVenues: ReadonlyArray<string>,
  options: Array<string>
) {
  const excluded = new Set(unselectedVenues.map((venue) => venue.toLowerCase()))
  return options.filter((venue) => !excluded.has(venue.toLowerCase()))
}

function mergeChartVenueSelection(
  currentUnselected: ReadonlyArray<string>,
  chartVenues: ReadonlyArray<string>,
  nextSelection: "all" | Array<string>
) {
  const excluded = new Set(currentUnselected.map((venue) => venue.toLowerCase()))
  const selectedInChart =
    nextSelection === "all"
      ? new Set(chartVenues.map((venue) => venue.toLowerCase()))
      : new Set(nextSelection.map((venue) => venue.toLowerCase()))

  for (const venue of chartVenues) {
    const normalized = venue.toLowerCase()
    if (selectedInChart.has(normalized)) {
      excluded.delete(normalized)
    } else {
      excluded.add(normalized)
    }
  }

  return [...excluded].sort((left, right) => left.localeCompare(right))
}

function venuesForSamples(samples: Array<Sample>) {
  return uniqueSorted(samples.map((sample) => sample.venue))
}

function uniqueSorted(values: Array<string>) {
  return [...new Set(values)].sort((a, b) => a.localeCompare(b))
}

function isVisibleVenue(venue: string) {
  return !HIDDEN_FRONTEND_VENUES.has(venue.toLowerCase())
}

function formatWinnerDetail(row: SummaryRow | null, subtractNetworkFloor = false, companionMetric: "p50" | "p95" = "p95") {
  if (!row) {
    return "no matching data"
  }

  const companionValue =
    companionMetric === "p50"
      ? confirmP50(row, subtractNetworkFloor)
      : confirmP95(row, subtractNetworkFloor)

  return (
    <span className="inline-flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5">
      <VenueName venue={row.venue} />
      <span>/ {companionMetric} {formatLatency(companionValue)}</span>
      <span>/ {formatCount(row.ok)} samples</span>
    </span>
  )
}

function isRankableSummaryRow(row: SummaryRow) {
  const p50 = confirmP50(row)
  return row.ok > 0 && Number.isFinite(p50) && p50 > 0
}

function orderType(value: string | undefined) {
  return value && value.length > 0 ? value : "unknown"
}

function isPostOnlyOrder(value: string | undefined) {
  return orderType(value).toLowerCase() === "post_only"
}

function isTakerOrder(value: string | undefined) {
  const normalized = orderType(value).toLowerCase()
  return ["market", "ioc", "immediate_or_cancel", "fok", "fill_or_kill"].includes(normalized)
}

function CancelScenarioToggle({
  onChange,
  value,
}: {
  onChange: (value: CancelChartScenario) => void
  value: CancelChartScenario
}) {
  const options: Array<{ label: string; value: CancelChartScenario }> = [
    { label: "Single", value: "single" },
    { label: "Batch", value: "batch" },
  ]

  return (
    <div className="flex h-8 overflow-hidden rounded-sm border border-border bg-surface-1 text-[11px]">
      {options.map((option) => (
        <button
          key={option.value}
          type="button"
          onClick={() => onChange(option.value)}
          className={`px-2.5 ${
            value === option.value
              ? "bg-primary/15 text-foreground ring-1 ring-inset ring-primary/40"
              : "text-muted-foreground hover:bg-surface-2 hover:text-foreground"
          }`}
          aria-pressed={value === option.value}
        >
          {option.label}
        </button>
      ))}
    </div>
  )
}
