export const SERVER_UNREACHABLE = 'Cannot reach the ARTEX-CC server. Check that it is running, then try again.'

// fetch rejects with a TypeError when no response arrives; the server's own messages are lowercase fragments.
export function authErrorText(err: unknown): string {
  if (!(err instanceof Error) || err instanceof TypeError) return SERVER_UNREACHABLE
  if (err.message === 'invalid password') return 'Incorrect password. Try again.'
  const text = err.message.charAt(0).toUpperCase() + err.message.slice(1)
  return /[.!?]$/.test(text) ? text : `${text}.`
}
