import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from './ui/dialog'
import { Kbd } from './ui/kbd'

const SHORTCUTS = [
  {
    section: 'General',
    items: [
      { key: '⌘K / Ctrl+K', label: 'Open search' },
      { key: '⌘B / Ctrl+B', label: 'Toggle sidebar' },
      { key: '?', label: 'Toggle this help' },
    ],
  },
  {
    section: 'Navigation',
    items: [
      { key: '1', label: 'Dashboard' },
      { key: '2', label: 'Graph' },
      { key: '3', label: 'Findings' },
      { key: '4', label: 'Traffic' },
      { key: '5', label: 'Assets' },
      { key: '6', label: 'Activity' },
      { key: '7', label: 'Coverage' },
      { key: '8', label: 'Credentials' },
      { key: '9', label: 'Report' },
      { key: '0', label: 'Settings' },
    ],
  },
  {
    section: 'Graph',
    items: [
      { key: 'F', label: 'Fit graph to view' },
      { key: '←↑↓→', label: 'Move between nodes' },
      { key: 'Enter', label: 'Open the focused node' },
    ],
  },
  {
    section: 'Tables',
    items: [
      { key: '↑↓', label: 'Navigate rows' },
      { key: 'Esc', label: 'Close detail panel' },
    ],
  },
]

export function ShortcutsHelp({ open, onClose }: { open: boolean; onClose: () => void }) {
  return (
    <Dialog open={open} onOpenChange={v => { if (!v) onClose() }}>
      <DialogContent className="sm:max-w-xs" onEscapeKeyDown={e => e.stopPropagation()}>
        <DialogHeader>
          <DialogTitle>Keyboard shortcuts</DialogTitle>
          <DialogDescription className="sr-only">Shortcuts that work on every page</DialogDescription>
        </DialogHeader>
        {SHORTCUTS.map(group => (
          <section key={group.section}>
            <h3 className="mb-2 text-xs font-semibold text-muted-foreground">{group.section}</h3>
            <dl className="flex flex-col gap-1.5">
              {group.items.map(item => (
                <div key={item.key} className="flex items-center justify-between">
                  <dt>{item.label}</dt>
                  <dd><Kbd>{item.key}</Kbd></dd>
                </div>
              ))}
            </dl>
          </section>
        ))}
      </DialogContent>
    </Dialog>
  )
}
