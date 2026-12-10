import { createFileRoute } from "@tanstack/react-router"

import {
  proxyBenchJSONWithFallback,
  resolvePreviewVenuesFromRequest,
} from "@/api/bench.server"
import { resolveBenchWindow } from "@/api/bench-window.server"

const MAX_LIMIT = 100000

export const Route = createFileRoute("/api/bench/taker-cost-series")({
  server: {
    handlers: {
      GET: async ({ request }) => {
        const url = new URL(request.url)
        const limit = Number(url.searchParams.get("limit"))
        const resolved = await resolveBenchWindow(url.searchParams.get("window"))
        if ("response" in resolved) {
          return resolved.response
        }
        const safeLimit =
          Number.isInteger(limit) && limit > 0
            ? Math.min(limit, MAX_LIMIT)
            : 2000

        return proxyBenchJSONWithFallback(
          `/api/dashboard/taker-cost-series?window=${resolved.apiWindow}&limit=${safeLimit}`,
          [
            `/api/dashboard/samples?window=${resolved.apiWindow}&limit=${safeLimit}`,
            `/api/samples?window=${resolved.apiWindow}&limit=${safeLimit}`,
          ],
          { previewVenues: resolvePreviewVenuesFromRequest(request) }
        )
      },
    },
  },
})
