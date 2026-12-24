import { Search, X } from 'lucide-react'
import { cn } from '../lib/utils'
import { Input } from './ui/input'

export function SearchField({
  value,
  onChange,
  placeholder,
  label = placeholder,
  className,
  inputClassName,
}: {
  value: string
  onChange: (value: string) => void
  placeholder: string
  label?: string
  className?: string
  inputClassName?: string
}) {
  return (
    <div className={cn('relative w-full sm:max-w-sm', className)}>
      <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
      <Input
        value={value}
        onChange={e => onChange(e.target.value)}
        placeholder={placeholder}
        aria-label={label}
        className={cn('px-8', inputClassName)}
      />
      {value && (
        <button
          type="button"
          onClick={() => onChange('')}
          aria-label="Clear search"
          className="absolute top-0 right-0 flex size-8 items-center justify-center rounded-lg text-muted-foreground hover:text-foreground"
        >
          <X className="size-4" />
        </button>
      )}
    </div>
  )
}
