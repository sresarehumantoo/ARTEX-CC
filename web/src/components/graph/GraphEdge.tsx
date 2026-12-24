import { memo } from 'react'
import { getBezierPath, type EdgeProps } from '@xyflow/react'

export const GraphEdge = memo(function GraphEdge({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition }: EdgeProps) {
  const [path] = getBezierPath({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, curvature: 0.35 })
  return <path d={path} className="react-flow__edge-path" fill="none" />
})
