import { FileText, Pencil } from 'lucide-react'
import { TextBlock, ToolCard, type ToolCardProps } from './GenericCard'

function str(v: unknown): string {
  return typeof v === 'string' ? v : ''
}

function FilePath({ path }: { path: string }) {
  const cut = path.lastIndexOf('/') + 1
  return (
    <span className="flex min-w-0 font-mono text-muted-foreground" title={path}>
      <span className="min-w-0 truncate">{path.slice(0, cut)}</span>
      <span className="max-w-full shrink-0 truncate text-foreground">{path.slice(cut)}</span>
    </span>
  )
}

function Diff({ oldText, newText }: { oldText: string; newText: string }) {
  return (
    <pre className="max-h-80 overflow-auto rounded-md bg-background/60 py-1 font-mono text-xs">
      {oldText.split('\n').map((l, i) => (
        <div key={`o${i}`} className="bg-red-500/10 px-2 whitespace-pre-wrap break-all text-red-700 dark:text-red-400">
          {'- '}
          {l}
        </div>
      ))}
      {newText.split('\n').map((l, i) => (
        <div key={`n${i}`} className="bg-emerald-500/10 px-2 whitespace-pre-wrap break-all text-emerald-700 dark:text-emerald-400">
          {'+ '}
          {l}
        </div>
      ))}
    </pre>
  )
}

export function FileCard(props: ToolCardProps) {
  const { event } = props
  const input = event.input ?? {}
  const path = str(input.file_path) || str(input.path)
  const isEdit = event.tool_name === 'Edit' || event.tool_name === 'MultiEdit'
  const Icon = isEdit || event.tool_name === 'Write' ? Pencil : FileText
  const edits = Array.isArray(input.edits)
    ? (input.edits as Record<string, unknown>[]).map(e => ({ o: str(e.old_string), n: str(e.new_string) }))
    : [{ o: str(input.old_string), n: str(input.new_string) }]

  return (
    <ToolCard
      {...props}
      header={
        <>
          <Icon className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="shrink-0 font-mono text-sky-700 dark:text-sky-400">{event.tool_name}</span>
          <FilePath path={path} />
        </>
      }
    >
      <p className="font-mono text-xs break-all text-muted-foreground">{path}</p>
      {isEdit && edits.map((e, i) => <Diff key={i} oldText={e.o} newText={e.n} />)}
      {event.tool_name === 'Write' && <TextBlock label="Content" text={str(input.content)} />}
    </ToolCard>
  )
}
