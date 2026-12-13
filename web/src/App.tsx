import { lazy, Suspense } from 'react'
import { Spin } from '@douyinfe/semi-ui-19'
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom'
import { RequireAuth } from './auth'
import { AppShell } from './components/AppShell'
import {
  AssistantLayout,
  AssistantsIndexRedirect,
} from './components/AssistantLayout'
import { AssistantChatRedirect } from './pages/AssistantChatRedirect'
import { ChatSessionPage } from './pages/ChatSessionPage'
import { LoginPage } from './pages/LoginPage'
import { SettingsLayout } from './pages/SettingsLayout'
import { WorkspacePage } from './pages/WorkspacePage'

const RunsPage = lazy(() => import('./pages/RunsPage'))
const WorkbenchPage = lazy(() => import('./pages/WorkbenchPage').then(m => ({ default: m.WorkbenchPage })))
const TemplatesPage = lazy(() => import('./pages/TemplatesPage').then(m => ({ default: m.TemplatesPage })))
const BrowserPage = lazy(() => import('./pages/BrowserPage').then(m => ({ default: m.BrowserPage })))
const AssistantDetailPage = lazy(() => import('./pages/AssistantDetailPage').then(m => ({ default: m.AssistantDetailPage })))
const AssistantCreatePage = lazy(() => import('./pages/AssistantCreatePage').then(m => ({ default: m.AssistantCreatePage })))
const SettingsPage = lazy(() => import('./pages/SettingsPage').then(m => ({ default: m.SettingsPage })))

export default function App() {
  return (
    <Suspense fallback={<div className="rp-loading"><Spin /></div>}>
      <BrowserRouter>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="/" element={<Navigate to="/a" replace />} />
          <Route
            element={
              <RequireAuth>
                <AssistantLayout>
                  <AppShell />
                </AssistantLayout>
              </RequireAuth>
            }
          >
            <Route path="/a">
              <Route index element={<AssistantsIndexRedirect />} />
              <Route path="new" element={<AssistantCreatePage />} />
              <Route path=":assistantId" element={<AssistantDetailPage />} />
              <Route
                path=":assistantId/chat"
                element={<AssistantChatRedirect />}
              />
              <Route path=":assistantId/s/:id" element={<ChatSessionPage />} />
            </Route>
            <Route path="/settings" element={<SettingsLayout />}>
              <Route index element={<Navigate to="git" replace />} />
              <Route path=":section" element={<SettingsPage />} />
            </Route>
            <Route path="/runs/:runId?" element={<RunsPage />} />
            <Route path="/workspace" element={<WorkspacePage />} />
            <Route path="/registry" element={<TemplatesPage />} />
          </Route>
          <Route path="/chats" element={<Navigate to="/a" replace />} />
          <Route path="/chats/*" element={<Navigate to="/a" replace />} />
          <Route
            path="/browser"
            element={
              <RequireAuth>
                <BrowserPage />
              </RequireAuth>
            }
          />
          <Route
            path="/s/:id"
            element={
              <RequireAuth>
                <WorkbenchPage />
              </RequireAuth>
            }
          />
          <Route path="*" element={<Navigate to="/a" replace />} />
        </Routes>
      </BrowserRouter>
    </Suspense>
  )
}
