import { useQuery } from '@tanstack/react-query'
import { getGraph } from '../lib/api'
import type { GraphData } from '../lib/types'

const GRAPH_KEY = ['graph'] as const
const EMPTY: GraphData = { nodes: [], edges: [] }

export function useGraphData() {
  const { data, isLoading, error, refetch } = useQuery({
    queryKey: GRAPH_KEY,
    queryFn: getGraph,
    staleTime: 30_000,
  })

  return {
    data: data ?? EMPTY,
    loading: isLoading,
    error: error ? (error instanceof Error ? error.message : 'Failed to fetch graph') : null,
    fetchGraph: refetch,
  }
}
