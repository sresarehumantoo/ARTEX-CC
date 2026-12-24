import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Bot, Plus } from 'lucide-react'
import { getAgents, type Agent } from '../lib/api/agents'
import { EmptyState, ErrorNotice } from '../components/DataStates'
import { Page, PageHeader } from '../components/layout/PageHeader'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '../components/ui/card'
import { Skeleton } from '../components/ui/skeleton'
import AgentDetail from './AgentDetail'

export default function Agents() {
  const { data, isLoading, error, refetch } = useQuery({ queryKey: ['agents'], queryFn: getAgents })
  const [editing, setEditing] = useState<Agent | null>(null)
  const [open, setOpen] = useState(false)

  const openAgent = (agent: Agent | null) => {
    setEditing(agent)
    setOpen(true)
  }

  return (
    <Page>
      <PageHeader
        title="Agents"
        description="Presets for chat conversations."
        actions={
          <Button size="sm" onClick={() => openAgent(null)}>
            <Plus /> New agent
          </Button>
        }
      />

      {error && <ErrorNotice what="agents" error={error} stale={!!data} onRetry={() => refetch()} />}

      {isLoading && (
        <div role="status" aria-label="Loading agents" className="grid gap-3 md:grid-cols-2 lg:grid-cols-3">
          {[0, 1, 2].map(i => <Skeleton key={i} className="h-32 rounded-xl" />)}
        </div>
      )}

      {data && data.length === 0 && (
        <EmptyState
          icon={Bot}
          title="No agents yet"
          description="An agent preset sets the system prompt, model and tools a chat conversation starts with."
          action={
            <Button size="sm" onClick={() => openAgent(null)}>
              <Plus /> New agent
            </Button>
          }
        />
      )}

      {data && data.length > 0 && (
        <div className="grid gap-3 md:grid-cols-2 lg:grid-cols-3">
          {data.map(agent => (
            <button
              key={agent.id}
              type="button"
              onClick={() => openAgent(agent)}
              className="text-left rounded-xl outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
            >
              <Card className="h-full transition-colors duration-150 hover:bg-muted/50">
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <Bot className="size-4 text-muted-foreground" />
                    <span className="truncate">{agent.name}</span>
                  </CardTitle>
                  <CardDescription className="line-clamp-2">
                    {agent.description || 'No description'}
                  </CardDescription>
                </CardHeader>
                <CardContent className="mt-auto flex flex-wrap gap-2">
                  {agent.model && <Badge variant="secondary">{agent.model}</Badge>}
                  <Badge variant="outline">
                    {agent.allowed_tools.length} {agent.allowed_tools.length === 1 ? 'tool' : 'tools'}
                  </Badge>
                </CardContent>
              </Card>
            </button>
          ))}
        </div>
      )}

      <AgentDetail open={open} agent={editing} onOpenChange={setOpen} />
    </Page>
  )
}
