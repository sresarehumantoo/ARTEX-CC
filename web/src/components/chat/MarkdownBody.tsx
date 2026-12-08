import Markdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '../ui/table'
import { cn } from '../../lib/utils'
import { CodeBlock } from './CodeBlock'

// Assistant text can be steered by a target and an image loads with no click,
// so only same-origin images render. react-markdown already drops data: and
// blob: URLs before they get here.
function sameOriginImageSrc(src: string | undefined, origin: string): string | undefined {
  if (!src) return undefined
  let url: URL
  try {
    url = new URL(src, origin)
  } catch {
    return undefined
  }
  if (url.origin !== origin || url.username !== '' || url.password !== '') return undefined
  return url.pathname + url.search + url.hash
}

function httpHref(src: string | undefined): string | undefined {
  if (!src) return undefined
  try {
    const url = new URL(src)
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : undefined
  } catch {
    return undefined
  }
}

export function MarkdownBody({ text, className }: { text: string; className?: string }) {
  return (
    <div className={cn('min-w-0 space-y-2 text-sm leading-relaxed break-words', className)}>
      <Markdown
        remarkPlugins={[remarkGfm]}
        components={{
          a: ({ node: _node, ...props }) => (
            <a {...props} target="_blank" rel="noopener noreferrer" className="text-primary underline underline-offset-2" />
          ),
          img: ({ node: _node, src, alt, ...props }) => {
            const raw = typeof src === 'string' ? src : undefined
            const safe = sameOriginImageSrc(raw, window.location.origin)
            if (safe) return <img {...props} src={safe} alt={alt} className="max-w-full" />
            const label = (
              <>
                {alt ? `${alt} ` : null}
                {raw ? <span className="font-mono text-xs break-all">{raw}</span> : null}
              </>
            )
            const href = httpHref(raw)
            return href ? (
              <a href={href} target="_blank" rel="noopener noreferrer" className="text-primary underline underline-offset-2">
                {label}
              </a>
            ) : (
              <span className="text-muted-foreground">{label}</span>
            )
          },
          p: ({ node: _node, ...props }) => <p {...props} className="whitespace-pre-wrap" />,
          ul: ({ node: _node, ...props }) => <ul {...props} className="list-disc space-y-1 pl-5" />,
          ol: ({ node: _node, ...props }) => <ol {...props} className="list-decimal space-y-1 pl-5" />,
          h1: ({ node: _node, ...props }) => <h1 {...props} className="text-base font-semibold" />,
          h2: ({ node: _node, ...props }) => <h2 {...props} className="text-sm font-semibold" />,
          h3: ({ node: _node, ...props }) => <h3 {...props} className="text-sm font-medium" />,
          blockquote: ({ node: _node, ...props }) => (
            <blockquote {...props} className="border-l-2 border-border pl-3 text-muted-foreground" />
          ),
          pre: ({ children }) => <>{children}</>,
          code: ({ node: _node, className: cls, children, ...props }) => {
            const lang = /language-(\w+)/.exec(cls ?? '')?.[1]
            const text = String(children)
            if (!lang && !text.includes('\n')) {
              return (
                <code {...props} className="rounded bg-muted px-1 py-0.5 font-mono text-xs">
                  {children}
                </code>
              )
            }
            return <CodeBlock code={text.replace(/\n$/, '')} language={lang} />
          },
          table: ({ node: _node, ...props }) => <Table {...props} />,
          thead: ({ node: _node, ...props }) => <TableHeader {...props} />,
          tbody: ({ node: _node, ...props }) => <TableBody {...props} />,
          tr: ({ node: _node, ...props }) => <TableRow {...props} />,
          th: ({ node: _node, ...props }) => <TableHead {...props} />,
          td: ({ node: _node, ...props }) => <TableCell {...props} />,
        }}
      >
        {text}
      </Markdown>
    </div>
  )
}
