import {
  Background,
  BackgroundVariant,
  MiniMap,
  NodeToolbar,
  Position,
  ReactFlow,
  ReactFlowProvider,
  getViewportForBounds,
  useReactFlow,
  useViewportStore,
  type Edge,
  type Node,
  type NodeTypes,
  type OnNodesChange,
  type Viewport,
} from '@xyflow/react'
import '@xyflow/react/dist/style.css'
import '../../graph.css'
import { useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState, type KeyboardEvent, type ReactNode, type Ref, type SyntheticEvent } from 'react'
import { ArrowRight, Maximize, Minus, Plus, Sparkles } from 'lucide-react'
import { cn } from '../../lib/utils'
import { Button } from '../ui/button'
import { GraphEdge } from './GraphEdge'
import { NODE_HEIGHT, NODE_WIDTH, boundsOf, layoutAll, neighborInDirection, placeNew, type Point, type Positions, type Rect } from './layout'

const edgeTypes = { graph: GraphEdge }

const MIN_ZOOM = 0.04
const MAX_ZOOM = 1.75
// Below this the whole graph is a map rather than something to read, so the
// first view opens on the home nodes instead.
const OVERVIEW_ZOOM = 0.38
const READING_ZOOM = 0.55
const NARROW = 576
const PANEL_WIDTH = 360

const SETTLE_MS = 300
const PREVIEW_DELAY_MS = 220

export interface CanvasNode {
  id: string
  data: object
  label: string
  tone: string
}

export interface CanvasEdge {
  id: string
  source: string
  target: string
  className?: string
}

export interface CanvasHandle {
  focus: (ids: string[]) => void
}

interface Props {
  ref?: Ref<CanvasHandle>
  nodes: CanvasNode[]
  edges: CanvasEdge[]
  card: NodeTypes[string]
  home: string[]
  lit: ReadonlySet<string> | null
  selectedId: string | null
  markedId?: string | null
  panelOpen?: boolean
  onSelect: (id: string | null, opts?: { keyboard: boolean }) => void
  onPreview?: (id: string | null) => void
  renderPreview?: (id: string) => ReactNode
  legend: ReactNode
  toolbar?: ReactNode
}

interface Layout {
  positions: Positions
  added: ReadonlySet<string>
  latest: string[]
  generation: number
  loose: boolean
}

const EMPTY_LAYOUT: Layout = { positions: new Map(), added: new Set(), latest: [], generation: 0, loose: false }

function arrange(prev: Layout, ids: string[], edges: CanvasEdge[]): Layout {
  if (!ids.some((id) => prev.positions.has(id))) {
    return { positions: layoutAll(ids, edges), added: new Set(), latest: [], generation: prev.generation + 1, loose: false }
  }
  const { positions, added } = placeNew(prev.positions, ids, edges)
  return {
    positions,
    added: new Set([...prev.added, ...added]),
    latest: added,
    generation: prev.generation,
    loose: prev.loose || added.length > 0,
  }
}

// React Flow's own hint says Delete removes a node, which nothing here does.
const ARIA_LABELS = {
  'node.a11yDescription.default': 'Press enter or space to open a node, and the arrow keys to move between nodes.',
  'node.a11yDescription.keyboardDisabled': 'Press enter or space to open a node, and the arrow keys to move between nodes.',
}

// Runs for every node on each update, where cn's Tailwind merging would be most of the cost.
function classes(...names: (string | false | undefined)[]): string {
  return names.filter(Boolean).join(' ')
}

function motionMs(ms: number): number {
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : ms
}

function detailLevel(zoom: number): 'near' | 'mid' | 'far' {
  if (zoom >= 0.8) return 'near'
  return zoom >= 0.26 ? 'mid' : 'far'
}

function Canvas({
  ref, nodes, edges, card, home, lit, selectedId, markedId = null, panelOpen = false,
  onSelect, onPreview, renderPreview, legend, toolbar,
}: Props) {
  const flow = useReactFlow()
  const width = useViewportStore((s) => s.width)
  const height = useViewportStore((s) => s.height)
  const detail = useViewportStore((s) => detailLevel(s.transform[2]))
  const container = useRef<HTMLDivElement>(null)

  const [layout, setLayout] = useState(EMPTY_LAYOUT)
  let current = layout
  if (nodes.length !== layout.positions.size || nodes.some((n) => !layout.positions.has(n.id))) {
    current = arrange(layout, nodes.map((n) => n.id), edges)
    setLayout(current)
  }
  const { positions, added, latest, generation, loose } = current

  const [ready, setReady] = useState(false)
  const [settling, setSettling] = useState(false)
  const [activeId, setActiveId] = useState<string | null>(null)
  const [previewId, setPreviewId] = useState<string | null>(null)
  const [arrivals, setArrivals] = useState<string[]>([])
  // True while the whole graph is in view because we put it there. The operator
  // panning or zooming ends it, and from then on the viewport is theirs.
  const following = useRef(false)
  const previewTimer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const settleTimer = useRef<ReturnType<typeof setTimeout>>(undefined)

  const narrow = width < NARROW
  const insets = useMemo(() => ({
    top: narrow ? 112 : 68,
    right: panelOpen && !narrow ? PANEL_WIDTH + 16 : 16,
    bottom: panelOpen && narrow ? Math.round(height * 0.55) + 12 : narrow ? 68 : 64,
    left: 16,
  }), [narrow, panelOpen, height])

  const viewportFor = useCallback((rect: Rect, min: number, max: number): Viewport => {
    const px = (n: number) => `${n}px` as const
    const padding = { top: px(insets.top), right: px(insets.right), bottom: px(insets.bottom), left: px(insets.left) }
    return getViewportForBounds(rect, width, height, min, max, padding)
  }, [width, height, insets])

  const move = useCallback((viewport: Viewport, ms: number) => {
    void flow.setViewport(viewport, { duration: motionMs(ms) })
  }, [flow])

  const fitAll = useCallback((ms: number) => {
    const rect = boundsOf(positions.keys(), positions)
    if (!rect) return
    following.current = true
    setArrivals([])
    move(viewportFor(rect, MIN_ZOOM, 1), ms)
  }, [positions, viewportFor, move])

  const focus = useCallback((ids: string[], ms = SETTLE_MS) => {
    let rect = boundsOf(ids, positions)
    if (!rect || width === 0) return
    following.current = false
    if (viewportFor(rect, 0, 1).zoom < READING_ZOOM) rect = boundsOf(ids.slice(-1), positions)!
    move(viewportFor(rect, READING_ZOOM, narrow ? 0.7 : 0.85), ms)
  }, [positions, viewportFor, move, width, narrow])

  const inView = useCallback((id: string, margin: number) => {
    const p = positions.get(id)
    if (!p) return true
    const { x, y, zoom } = flow.getViewport()
    const left = p.x * zoom + x
    const top = p.y * zoom + y
    return left >= insets.left - margin && top >= insets.top - margin &&
      left + NODE_WIDTH * zoom <= width - insets.right + margin &&
      top + NODE_HEIGHT * zoom <= height - insets.bottom + margin
  }, [positions, flow, insets, width, height])

  const reveal = useCallback((id: string) => {
    if (inView(id, 12)) return
    const rect = boundsOf([id], positions)
    if (!rect) return
    following.current = false
    const { zoom } = flow.getViewport()
    move(viewportFor(rect, zoom, zoom), SETTLE_MS)
  }, [inView, positions, flow, viewportFor, move])

  useImperativeHandle(ref, () => ({ focus }), [focus])

  const shownGeneration = useRef(0)
  useEffect(() => {
    if (width === 0 || height === 0) return
    if (shownGeneration.current !== generation) {
      const first = shownGeneration.current === 0
      shownGeneration.current = generation
      const all = boundsOf(positions.keys(), positions)
      if (!all) return
      const ms = first ? 0 : SETTLE_MS
      const fits = viewportFor(all, 0, 1).zoom >= OVERVIEW_ZOOM
      if (selectedId && positions.has(selectedId)) focus([selectedId], ms)
      else if (fits) fitAll(ms)
      else focus(home, ms)
      setReady(true)
    } else if (following.current && !panelOpen) {
      fitAll(0)
    }
    // Runs for a new layout or a resized container, not when the data behind the callbacks changes.
  }, [generation, width, height])

  useEffect(() => {
    if (latest.length === 0 || !ready) return
    const outside = latest.filter((id) => !inView(id, 8))
    if (outside.length === 0) return
    if (following.current && !panelOpen) fitAll(SETTLE_MS)
    else setArrivals((prev) => [...prev, ...outside])
    // Runs once per batch of new nodes.
  }, [latest])

  useEffect(() => {
    if (selectedId && ready) reveal(selectedId)
    // Runs when the selection moves; panning away from it afterwards is up to the operator.
  }, [selectedId])

  useEffect(() => () => {
    clearTimeout(previewTimer.current)
    clearTimeout(settleTimer.current)
  }, [])

  const showPreview = useCallback((id: string | null) => {
    clearTimeout(previewTimer.current)
    const apply = () => {
      setPreviewId(id)
      onPreview?.(id)
    }
    if (id) previewTimer.current = setTimeout(apply, PREVIEW_DELAY_MS)
    else apply()
  }, [onPreview])

  function tidy() {
    setSettling(true)
    clearTimeout(settleTimer.current)
    settleTimer.current = setTimeout(() => setSettling(false), motionMs(SETTLE_MS))
    setLayout((l) => ({
      positions: layoutAll([...l.positions.keys()], edges),
      added: new Set(),
      latest: [],
      generation: l.generation + 1,
      loose: false,
    }))
  }

  const tabStop = activeId && positions.has(activeId) ? activeId : selectedId ?? home[0] ?? nodes[0]?.id
  const nodeCache = useRef(new Map<string, Node>())
  const flowNodes = useMemo(() => {
    const next = new Map<string, Node>()
    for (const n of nodes) {
      const position = positions.get(n.id) as Point
      const className = classes(
        added.has(n.id) && 'entering',
        lit?.has(n.id) && 'lit',
        n.id === selectedId && 'is-selected',
        n.id === markedId && 'is-marked',
        n.id === tabStop && 'is-tab-stop',
      )
      // One tab stop for the whole graph; the arrow keys move between nodes.
      const tabIndex = n.id === tabStop ? 0 : -1
      const prev = nodeCache.current.get(n.id)
      if (prev && prev.data === n.data && prev.position === position && prev.className === className && prev.domAttributes?.tabIndex === tabIndex) {
        next.set(n.id, prev)
        continue
      }
      next.set(n.id, {
        id: n.id,
        type: 'card',
        position,
        data: n.data as Record<string, unknown>,
        className,
        domAttributes: { tabIndex },
        ariaRole: 'button',
        ariaLabel: n.label,
        width: NODE_WIDTH,
        height: NODE_HEIGHT,
        measured: { width: NODE_WIDTH, height: NODE_HEIGHT },
      })
    }
    nodeCache.current = next
    return [...next.values()]
  }, [nodes, positions, added, lit, selectedId, markedId, tabStop])

  const edgeCache = useRef(new Map<string, Edge>())
  const flowEdges = useMemo(() => {
    const next = new Map<string, Edge>()
    for (const e of edges) {
      if (!positions.has(e.source) || !positions.has(e.target)) continue
      const className = classes(
        e.className,
        (added.has(e.source) || added.has(e.target)) && 'entering',
        lit?.has(e.source) && lit.has(e.target) && 'lit',
      )
      const prev = edgeCache.current.get(e.id)
      next.set(e.id, prev?.className === className ? prev : { id: e.id, source: e.source, target: e.target, type: 'graph', className })
    }
    edgeCache.current = next
    return [...next.values()]
  }, [edges, positions, added, lit])

  const tones = useMemo(() => new Map(nodes.map((n) => [n.id, `tone-${n.tone}`])), [nodes])
  const nodeTypes = useMemo(() => ({ card }), [card])

  const onNodesChange = useCallback<OnNodesChange>((changes) => {
    const moved = changes.getByType('position').flatMap((c) => (c.position ? [[c.id, c.position] as const] : []))
    if (moved.length === 0) return
    setLayout((l) => ({ ...l, positions: new Map([...l.positions, ...moved]), latest: [], loose: true }))
  }, [])

  const nodeElement = (id: string) => container.current?.querySelector<HTMLElement>(`.react-flow__node[data-id="${CSS.escape(id)}"]`)

  function onKeyDown(e: KeyboardEvent) {
    if (e.ctrlKey || e.metaKey || e.altKey) return
    const id = (e.target as HTMLElement).closest<HTMLElement>('.react-flow__node')?.dataset.id
    if (!id) return
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault()
      onSelect(id, { keyboard: true })
    } else if (e.key.startsWith('Arrow')) {
      e.preventDefault()
      const to = neighborInDirection(id, e.key, positions, edges)
      if (!to) return
      setActiveId(to)
      nodeElement(to)?.focus({ preventScroll: true })
      if (selectedId) onSelect(to)
      else reveal(to)
    }
  }

  useEffect(() => {
    function onKey(e: globalThis.KeyboardEvent) {
      if (e.key !== 'f' || e.ctrlKey || e.metaKey || e.altKey) return
      const target = e.target as HTMLElement
      if (['INPUT', 'TEXTAREA', 'SELECT'].includes(target.tagName) || target.closest('[role="dialog"]')) return
      fitAll(SETTLE_MS)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [fitAll])

  const zoomBy = (zoom: 'zoomIn' | 'zoomOut') => {
    following.current = false
    void flow[zoom]({ duration: motionMs(150) })
  }

  // React Flow reports moves made on the minimap as if the page had made them.
  function releaseFromMinimap(e: SyntheticEvent) {
    if ((e.target as Element).closest('.react-flow__minimap')) following.current = false
  }

  const previewAt = previewId && previewId !== selectedId ? positions.get(previewId) : undefined
  const { y: panY, zoom } = flow.getViewport()
  const previewBelow = previewAt !== undefined && previewAt.y * zoom + panY < height / 2

  return (
    <div
      ref={container}
      className={cn(
        'graph-canvas',
        detail !== 'near' && 'is-compact',
        detail === 'far' && 'is-far',
        lit && 'has-lit',
        settling && 'is-settling',
        ready && 'is-ready',
      )}
      onKeyDown={onKeyDown}
      onPointerDownCapture={releaseFromMinimap}
      onWheelCapture={releaseFromMinimap}
    >
      <div className="pointer-events-none absolute inset-x-3 top-3 z-10 flex flex-wrap items-start gap-2 *:pointer-events-auto">
        {toolbar}
        {arrivals.length > 0 && (
          <Button size="lg" className="shadow-sm animate-in fade-in duration-200" onClick={() => { focus(arrivals); setArrivals([]) }}>
            {arrivals.length} new {arrivals.length === 1 ? 'node' : 'nodes'}
            <ArrowRight />
          </Button>
        )}
      </div>
      <ReactFlow
        nodes={flowNodes}
        edges={flowEdges}
        nodeTypes={nodeTypes}
        edgeTypes={edgeTypes}
        onNodesChange={onNodesChange}
        onNodeClick={(_, node) => {
          showPreview(null)
          setActiveId(node.id)
          onSelect(node.id)
        }}
        onPaneClick={() => onSelect(null)}
        onNodeMouseEnter={(_, node) => showPreview(node.id)}
        onNodeMouseLeave={() => showPreview(null)}
        ariaLabelConfig={ARIA_LABELS}
        onNodeDragStart={() => {
          following.current = false
          showPreview(null)
        }}
        onMoveStart={(event) => {
          if (event) following.current = false
          showPreview(null)
        }}
        onMoveEnd={() => setArrivals((prev) => (prev.some((id) => inView(id, 0)) ? prev.filter((id) => !inView(id, 0)) : prev))}
        nodesConnectable={false}
        edgesFocusable={false}
        elementsSelectable={false}
        disableKeyboardA11y
        nodeDragThreshold={4}
        deleteKeyCode={null}
        selectionKeyCode={null}
        multiSelectionKeyCode={null}
        minZoom={MIN_ZOOM}
        maxZoom={MAX_ZOOM}
        proOptions={{ hideAttribution: true }}
      >
        <Background variant={BackgroundVariant.Dots} gap={24} size={1.5} />
        {!narrow && (
          <MiniMap
            nodeClassName={(node) => tones.get(node.id) ?? ''}
            style={{ width: 160, height: 104 }}
            pannable
            zoomable
            ariaLabel="Map of the whole graph"
          />
        )}
        {previewAt && renderPreview && (
          <NodeToolbar nodeId={previewId!} isVisible position={previewBelow ? Position.Bottom : Position.Top} offset={8}>
            {renderPreview(previewId!)}
          </NodeToolbar>
        )}
      </ReactFlow>
      <div className="pointer-events-none absolute bottom-3 left-3 right-3 z-10 flex items-end gap-2 *:pointer-events-auto">
        <div role="group" aria-label="View" className="flex rounded-lg border border-border bg-card p-0.5 shadow-sm">
          {!narrow && (
            <>
              <Button variant="ghost" size="icon" aria-label="Zoom out" title="Zoom out" onClick={() => zoomBy('zoomOut')}><Minus /></Button>
              <Button variant="ghost" size="icon" aria-label="Zoom in" title="Zoom in" onClick={() => zoomBy('zoomIn')}><Plus /></Button>
            </>
          )}
          <Button variant="ghost" size="icon" aria-label="Fit graph to view" title="Fit graph to view (F)" onClick={() => fitAll(SETTLE_MS)}><Maximize /></Button>
          <Button variant="ghost" size="icon" aria-label="Tidy layout" title="Tidy layout" disabled={!loose} onClick={tidy}><Sparkles /></Button>
        </div>
        {legend}
      </div>
    </div>
  )
}

export function GraphCanvas(props: Props) {
  return (
    <ReactFlowProvider>
      <Canvas {...props} />
    </ReactFlowProvider>
  )
}
