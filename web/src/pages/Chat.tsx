import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link, useSearchParams } from 'react-router-dom'
import { ArrowLeft, MessageSquare, Power, Square } from 'lucide-react'
import { ConversationSignInNotice } from '../components/claude/ConversationSignInNotice'
import { NoBinaryPanel, SignInPanel } from '../components/claude/SignInPanel'
import { Composer, MESSAGE_BOX_ID } from '../components/chat/Composer'
import { ModelOptions } from '../components/chat/ModelOptions'
import { ConversationList, RunningDot } from '../components/chat/ConversationList'
import { UsageBar } from '../components/chat/UsageBar'
import { HealthBar } from '../components/chat/HealthBar'
import { Transcript } from '../components/chat/Transcript'
import { modelSwitchNote, staleModel, stopProcessTitle } from '../components/chat/model-switch'
import { WrapupGateDialog, useWrapupGate } from '../components/chat/WrapupPrompt'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { SelectRoot, SelectTrigger, SelectContent, SelectItem, SelectValue } from '../components/ui/select'
import { useClaudeSignIn } from '../hooks/useClaudeSignIn'
import { useChatComposer } from '../hooks/useChatComposer'
import { useConversations } from '../hooks/useConversations'
import { useConversationStream } from '../hooks/useConversationStream'
import { FALLBACK_MODELS, getLLMSettings, getLLMStatus, llmSettingsKey, llmStatusKey } from '../lib/api/llm'
import { HOST_ACCOUNT, signInPath } from '../lib/api/accounts'
import type { ChatEvent } from '../lib/chat-types'
import { cn } from '../lib/utils'

const PANE = 'rounded-xl bg-card ring-1 ring-foreground/10'
const PILL_TRIGGER =
  "gap-1.5 rounded-full border-border/60 bg-muted/30 pr-2 pl-3 text-sm text-muted-foreground hover:bg-muted/60 hover:text-foreground data-[size=sm]:h-8 data-[size=sm]:rounded-full dark:bg-muted/30 dark:hover:bg-muted/60 [&_svg:not([class*='size-'])]:size-3.5"

function lastUsage(events: ChatEvent[]) {
  for (let i = events.length - 1; i >= 0; i--) {
    if (events[i].kind === 'result' && events[i].usage) return events[i].usage!
  }
  return null
}

export default function Chat() {
  const [params, setParams] = useSearchParams()
  const activeId = params.get('c')
  const [newModel, setNewModel] = useState('sonnet')
  const { data: llmStatus } = useQuery({ queryKey: llmStatusKey, queryFn: getLLMStatus })
  const models = llmStatus?.models ?? FALLBACK_MODELS
  const { data: llmSettings } = useQuery({ queryKey: llmSettingsKey, queryFn: getLLMSettings })
  const signIn = useClaudeSignIn()
  const { accounts } = signIn
  // A sign-in begun here returns with the new account in the URL.
  const [pickedAccount, setPickedAccount] = useState(params.get('account'))
  const picked = pickedAccount === HOST_ACCOUNT || accounts.some(a => a.id === pickedAccount) ? pickedAccount : null
  const defaultAccount = llmSettings?.default_account || HOST_ACCOUNT
  // Until the operator picks one, new conversations take the server's default
  // account, or a signed-in one when that has no login.
  const fallbackAccount = signIn.stateOf(defaultAccount) === 'signed_out' ? signIn.signedIn[0] : undefined
  const newAccount = picked ?? fallbackAccount ?? defaultAccount
  const newSignedOut = signIn.stateOf(newAccount) === 'signed_out'
  const { conversations, create, rename, remove } = useConversations()
  const conversation = conversations.find(c => c.id === activeId) ?? null
  const stream = useConversationStream(conversation?.id ?? null)
  const composer = useChatComposer(conversation?.id ?? null)
  const pendingWrapup = useWrapupGate()
  const [gateOpen, setGateOpen] = useState(false)

  const status = stream.status ?? conversation?.status ?? null
  const usage = useMemo(() => lastUsage(stream.events), [stream.events])

  function select(id: string | null) {
    const next = new URLSearchParams(params)
    if (id) next.set('c', id)
    else next.delete('c')
    next.delete('account')
    setParams(next)
  }

  function createAndSelect(model: string, account = picked || llmSettings ? newAccount : undefined) {
    create.mutate({ model, account_id: account }, { onSuccess: c => select(c.id) })
  }

  function handleDelete(ids: string[]) {
    remove.mutate(ids, { onSuccess: () => activeId && ids.includes(activeId) && select(null) })
  }

  return (
    <div
      className={cn(
        'grid h-full gap-3 p-3 lg:grid-cols-[18rem_1fr] lg:grid-rows-1',
        conversation ? 'grid-rows-1' : 'grid-rows-[minmax(0,1fr)_auto]',
      )}
    >
      <ConversationList
        className={cn(conversation && 'max-lg:hidden')}
        conversations={conversations}
        activeId={activeId}
        onSelect={select}
        onNew={() => createAndSelect(newModel)}
        onRename={(id, title) => rename.mutate({ id, title })}
        onDelete={handleDelete}
        creating={create.isPending}
      />

      {conversation ? (
        <div className={`${PANE} flex min-h-0 min-w-0 flex-col`}>
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1 border-b border-border px-3 py-2">
            <Button
              size="icon"
              variant="ghost"
              className="-ml-1.5 pointer-coarse:size-10 lg:hidden"
              onClick={() => select(null)}
              aria-label="All conversations"
            >
              <ArrowLeft />
            </Button>
            <h2 className="min-w-0 flex-1 truncate text-sm font-medium">{conversation.title}</h2>
            <div className="flex min-w-0 items-center gap-2 max-lg:order-last max-lg:w-full">
              <Badge className="px-1.5 py-0 text-xs whitespace-nowrap">{staleModel(conversation) ?? conversation.model}</Badge>
              {(conversation.account_id || accounts.length > 0) && (
                <Badge variant="outline" className="px-1.5 py-0 text-xs" title="Claude account">
                  {signIn.labelOf(conversation.account_id || HOST_ACCOUNT)}
                </Badge>
              )}
              <UsageBar usage={usage} />
              <HealthBar status={status} health={conversation.health} />
            </div>
            {status === 'running' && (
              <>
                <span className="flex items-center gap-1.5 text-xs text-sky-600 dark:text-sky-400">
                  <RunningDot />
                  Live
                </span>
                <Button
                  size="xs"
                  variant="destructive"
                  className="pointer-coarse:h-10 pointer-coarse:px-3"
                  onClick={() => composer.stop.mutate()}
                  aria-label="Stop"
                >
                  <Square className="fill-current" />
                  Stop
                </Button>
              </>
            )}
            {((status === 'idle' && conversation.process_running) || status === 'limited') && (
              <Button
                size="icon-xs"
                variant="ghost"
                className="text-muted-foreground pointer-coarse:size-10"
                onClick={e => {
                  composer.stop.mutate()
                  // The button goes away with the process. A keyboard press (detail 0) must not lose its place.
                  if (e.detail === 0) document.getElementById(MESSAGE_BOX_ID)?.focus()
                }}
                disabled={composer.stop.isPending}
                aria-label="Stop Claude's process"
                title={stopProcessTitle(conversation, status)}
              >
                <Power />
              </Button>
            )}
          </div>
          {stream.error && <div className="px-3 py-1 text-xs text-muted-foreground">{stream.error}</div>}
          <Transcript key={conversation.id} conversationId={conversation.id} events={stream.events} status={status} loading={stream.loading} />
          <ConversationSignInNotice
            conversation={conversation}
            status={status}
            signIn={signIn}
            onUseAccount={id =>
              conversation.session_id ? createAndSelect(conversation.model ?? newModel, id) : composer.setAccount.mutate(id)
            }
          />
          <Composer
            text={composer.text}
            onTextChange={composer.setText}
            onSubmit={() => (pendingWrapup && composer.text.trim() ? setGateOpen(true) : composer.submit())}
            onStop={() => composer.stop.mutate()}
            models={models}
            model={conversation.model ?? 'sonnet'}
            onModelChange={m => composer.setModel.mutate(m)}
            modelNote={modelSwitchNote(conversation, status)}
            {...(accounts.length > 0 && !conversation.session_id && status !== 'running'
              ? {
                  accounts: [{ id: HOST_ACCOUNT, label: 'Host login' }, ...accounts],
                  account: conversation.account_id || HOST_ACCOUNT,
                  onAccountChange: (a: string) => composer.setAccount.mutate(a === HOST_ACCOUNT ? '' : a),
                }
              : {})}
            status={status}
            sending={composer.send.isPending}
          />
          <WrapupGateDialog open={gateOpen} conversationId={conversation.id} onOpenChange={setGateOpen} onSend={composer.submit} />
        </div>
      ) : (
        <div className={`${PANE} flex min-h-0 min-w-0 flex-col items-center justify-center gap-3 p-6 text-center`}>
          {signIn.noBinary ? (
            <NoBinaryPanel checking={signIn.recheck.isPending} onRecheck={() => signIn.recheck.mutate(HOST_ACCOUNT)} />
          ) : newSignedOut && signIn.signedIn.length === 0 ? (
            <SignInPanel
              account={newAccount === HOST_ACCOUNT ? 'the server' : signIn.labelOf(newAccount)}
              checking={signIn.recheck.isPending}
              onRecheck={() => signIn.recheck.mutate(newAccount)}
            />
          ) : (
            <>
              <div className="flex size-12 items-center justify-center rounded-full bg-primary/10 text-primary">
                <MessageSquare className="size-6" />
              </div>
              <h2 className="text-base font-medium">Start a new conversation</h2>
              <p className="max-w-sm text-xs text-muted-foreground">
                Pick a model{accounts.length > 0 ? ' and a Claude account' : ''} and begin, or select an existing conversation from the list.
              </p>
              <div className="flex flex-wrap items-center justify-center gap-2">
                <SelectRoot value={newModel} onValueChange={setNewModel}>
                  <SelectTrigger size="sm" aria-label="Model" className={PILL_TRIGGER}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <ModelOptions models={models} />
                  </SelectContent>
                </SelectRoot>
                {accounts.length > 0 && llmSettings && (
                  <SelectRoot value={newAccount} onValueChange={setPickedAccount}>
                    <SelectTrigger size="sm" aria-label="Claude account" className={PILL_TRIGGER}>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {[HOST_ACCOUNT, ...accounts.map(a => a.id)].map(id => (
                        <SelectItem key={id} value={id}>
                          {signIn.labelOf(id)}
                          {signIn.stateOf(id) === 'signed_out' && ' (not signed in)'}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </SelectRoot>
                )}
                <Button size="sm" onClick={() => createAndSelect(newModel)} disabled={create.isPending}>
                  New conversation
                </Button>
              </div>
              {newSignedOut ? (
                <p className="text-xs text-muted-foreground">
                  {signIn.labelOf(newAccount)} is not signed in, so its messages will fail.{' '}
                  <Link to={signInPath('chat')} className="text-foreground underline underline-offset-4">
                    Sign in to Claude
                  </Link>
                </p>
              ) : (
                !picked &&
                fallbackAccount && (
                  <p className="text-xs text-muted-foreground">
                    {signIn.labelOf(defaultAccount)} is not signed in, so {signIn.labelOf(fallbackAccount)} is selected.
                  </p>
                )
              )}
            </>
          )}
        </div>
      )}
    </div>
  )
}
