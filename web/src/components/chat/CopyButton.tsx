import { useEffect, useState } from 'react'
import { Check, Copy } from 'lucide-react'
import { toast } from 'sonner'
import { cn } from '../../lib/utils'
import { Button } from '../ui/button'

export function CopyButton({ text, label, className }: { text: string; label: string; className?: string }) {
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const t = setTimeout(() => setCopied(false), 1500)
    return () => clearTimeout(t)
  }, [copied])

  async function copy() {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(true)
    } catch {
      toast.error('Could not copy', {
        description: 'The browser only allows copying over HTTPS or on localhost. Select the text and copy it by hand.',
      })
    }
  }

  return (
    <Button
      size="icon-xs"
      variant="ghost"
      onClick={copy}
      aria-label={copied ? 'Copied' : label}
      className={cn('text-muted-foreground pointer-coarse:size-9', className)}
    >
      {copied ? <Check className="animate-in fade-in text-emerald-600 duration-150 dark:text-emerald-400" /> : <Copy />}
    </Button>
  )
}
