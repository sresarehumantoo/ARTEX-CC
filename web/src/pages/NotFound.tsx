import { Link } from 'react-router-dom'
import { FileQuestion } from 'lucide-react'
import { Button } from '../components/ui/button'

export default function NotFound() {
  return (
    <div className="flex h-full flex-col items-center justify-center gap-4 p-6">
      <FileQuestion className="size-12 text-muted-foreground/50" />
      <div className="text-center">
        <h1 className="text-4xl font-bold text-foreground">404</h1>
        <p className="mt-2 text-sm text-muted-foreground">There is no page at this address.</p>
      </div>
      <Button variant="secondary" asChild>
        <Link to="/">Back to Dashboard</Link>
      </Button>
    </div>
  )
}
