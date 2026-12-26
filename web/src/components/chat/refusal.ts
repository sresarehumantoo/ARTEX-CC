const CYBER_PROGRAM = 'https://support.claude.com/en/articles/14604842'

export function refusalSummary(category: string, model?: string) {
  const why = category && category !== 'unspecified' ? ` (${category})` : ''
  return `${model || 'The model'} declined this request${why}, and no other model answered it.`
}

export const REFUSAL_NEXT =
  'It may decline later messages too while the request is in this conversation. ARTEX does not switch models or send it again; the choice is yours:'

export const REFUSAL_CHOICES = [
  'Pick another model below. Your next message continues this conversation on it.',
  'Start a new conversation. The engagement keeps its graph, so graph_overview brings it up to date.',
]

export function accessProgram(category: string) {
  return category === 'cyber' ? { label: "Apply to Anthropic's Cyber Verification Program", url: CYBER_PROGRAM } : undefined
}

export function refusalText(category: string) {
  const program = accessProgram(category)
  const choices = [...REFUSAL_CHOICES, ...(program ? [`${program.label}: ${program.url}`] : [])]
  return [refusalSummary(category), REFUSAL_NEXT, ...choices.map(c => `- ${c}`)].join('\n')
}
