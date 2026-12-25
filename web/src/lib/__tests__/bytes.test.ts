import { describe, expect, it } from 'vitest'
import { hexColumns, hexDump, textDump } from '../bytes'
import cases from './printable-bytes.json'

const bytes = (s: string) => Uint8Array.from(s, c => c.charCodeAt(0))

describe('textDump', () => {
  // tools/traffic_streams_test.go holds printableBytes to the same file.
  it.each(cases)('gives what agents get: $name', ({ hex, text }) => {
    expect(textDump(Uint8Array.from(hex.match(/../g) ?? [], h => parseInt(h, 16)))).toBe(text)
  })

  it('drops the carriage return of a line end and shows any other', () => {
    expect(textDump(bytes('+OK\r\ngood\revil'))).toBe('+OK\ngood\\x{0D}evil')
  })
})

describe('hexDump', () => {
  it('numbers rows from the offset and pads the last one', () => {
    expect(hexDump(bytes('SSH-2.0-\x00\xff'), 0x8000, 8)).toBe(
      '008000  53 53 48 2d 32 2e 30 2d  SSH-2.0-\n' + '008008  00 ff                    ..',
    )
  })

  it('fits the width', () => {
    expect(hexColumns(320)).toBe(8)
    expect(hexColumns(600)).toBe(16)
    expect(hexDump(new Uint8Array(16), 0, 16)).toHaveLength(73)
  })
})
