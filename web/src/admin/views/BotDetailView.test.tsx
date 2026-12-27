import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { api } from '../../api/client'
import { mockState } from '../../mocks/fixtures'
import { renderPage } from '../../test/renderPage'
import { AdminNavProvider } from '../nav'
import { BotDetailView } from './BotDetailView'

vi.mock('../../api/client', async (importOriginal) => {
  const mod = await importOriginal<typeof import('../../api/client')>()
  return { ...mod, api: vi.fn() }
})

const mockApi = vi.mocked(api)

beforeEach(() => {
  mockApi.mockReset()
  mockApi.mockImplementation((async (op: string) => {
    if (op === 'state') return mockState
    return { ok: true }
  }) as never)
})

describe('BotDetailView 次级管理员', () => {
  it('多选次级管理员并提交 action=admins', async () => {
    renderPage(
      <AdminNavProvider>
        <BotDetailView botId={2} />
      </AdminNavProvider>,
    )

    await userEvent.click(await screen.findByRole('checkbox', { name: '次级管理员 uid 200' }))
    await userEvent.click(screen.getByRole('button', { name: '保存次级管理员' }))

    await waitFor(() =>
      expect(
        mockApi.mock.calls.some(
          ([op, body]) =>
            op === 'bot' &&
            (body as Record<string, unknown>)?.action === 'admins' &&
            JSON.stringify((body as Record<string, unknown>)?.admin_ids) === '[200]',
        ),
      ).toBe(true),
    )
  })
})
