import { Terminal } from 'lucide-react'
import { TextBlock, ToolCard, type ToolCardProps } from './GenericCard'

export function BashCard(props: ToolCardProps) {
  const input = props.event.input ?? {}
  const command = typeof input.command === 'string' ? input.command : ''
  const description = typeof input.description === 'string' ? input.description : ''

  return (
    <ToolCard
      {...props}
      header={
        <>
          <Terminal className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="shrink-0 font-mono text-sky-700 dark:text-sky-400">{props.event.tool_name}</span>
          <span className="min-w-0 truncate text-muted-foreground">
            {description && <span className="mr-2 text-foreground">{description}</span>}
            <span className="font-mono">{command}</span>
          </span>
        </>
      }
    >
      {command && <TextBlock label="Command" text={command} />}
    </ToolCard>
  )
}
