import { useState, type ComponentProps } from 'react'
import { Eye, EyeOff } from 'lucide-react'
import { cn } from '../lib/utils'
import { Button } from './ui/button'
import { Input } from './ui/input'

export function PasswordInput({ className, ...props }: Omit<ComponentProps<typeof Input>, 'type'>) {
  const [visible, setVisible] = useState(false)
  const Icon = visible ? EyeOff : Eye
  return (
    <div className="relative">
      <Input type={visible ? 'text' : 'password'} spellCheck={false} autoCapitalize="none" className={cn('pr-10', className)} {...props} />
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        aria-label={visible ? 'Hide characters' : 'Show characters'}
        aria-controls={props.id}
        onClick={() => setVisible(v => !v)}
        className="absolute inset-y-0 right-1 my-auto text-muted-foreground"
      >
        <Icon />
      </Button>
    </div>
  )
}
