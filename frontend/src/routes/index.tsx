import { createFileRoute } from "@tanstack/react-router"

import { parsePreviewSearchParam } from "@/api/bench"
import { DashboardPage } from "@/components/dashboard/dashboard-page"

export const Route = createFileRoute("/")({
  validateSearch: (search: Record<string, unknown>) => {
    const preview = parsePreviewSearchParam(search.preview)
    return preview ? { preview } : {}
  },
  component: IndexRoute,
})

function IndexRoute() {
  const { preview } = Route.useSearch()
  return <DashboardPage preview={preview} />
}
