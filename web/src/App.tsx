import { lazy, Suspense } from 'react'
import { Spin } from '@douyinfe/semi-ui-19'
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom'
import { appBasePath } from './api'
import { RequireAdminRoute, RequireAuth } from './auth'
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
const WorkbenchPage = lazy(() =>
  import('./pages/WorkbenchPage').then((m) => ({ default: m.WorkbenchPage })),
)
const BrowserPage = lazy(() =>
  import('./pages/BrowserPage').then((m) => ({ default: m.BrowserPage })),
)
const AssistantDetailPage = lazy(() =>
  import('./pages/AssistantDetailPage').then((m) => ({
    default: m.AssistantDetailPage,
  })),
)
const AssistantCreatePage = lazy(() =>
  import('./pages/AssistantCreatePage').then((m) => ({
    default: m.AssistantCreatePage,
  })),
)
const PersonalSettingsPage = lazy(() =>
  import('./pages/settings/PersonalSettingsPage').then((m) => ({
    default: m.PersonalSettingsPage,
  })),
)
const AdminSettingsPage = lazy(() =>
  import('./pages/settings/AdminSettingsPage').then((m) => ({
    default: m.AdminSettingsPage,
  })),
)
const ProjectsPage = lazy(() =>
  import('./pages/ProjectsPage').then((m) => ({ default: m.ProjectsPage })),
)
const ProjectDetailPage = lazy(() =>
  import('./pages/ProjectDetailPage').then((m) => ({
    default: m.ProjectDetailPage,
  })),
)
const IssueDetailPage = lazy(() =>
  import('./pages/IssueDetailPage').then((m) => ({
    default: m.IssueDetailPage,
  })),
)
const FeedbackPage = lazy(() =>
  import('./pages/FeedbackPage').then((m) => ({ default: m.FeedbackPage })),
)
const RoutineDetailPage = lazy(() =>
  import('./pages/RoutineDetailPage').then((m) => ({
    default: m.RoutineDetailPage,
  })),
)

export default function App() {
  return (
    <Suspense
      fallback={
        <div className="rp-loading">
          <Spin />
        </div>
      }
    >
      <BrowserRouter basename={appBasePath() || '/'}>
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
                path=":assistantId/routines/:key"
                element={<RoutineDetailPage />}
              />
              <Route
                path=":assistantId/chat"
                element={<AssistantChatRedirect />}
              />
              <Route path=":assistantId/s/:id" element={<ChatSessionPage />} />
            </Route>
            <Route path="/settings" element={<SettingsLayout area="personal" />}>
              <Route index element={<Navigate to="accounts" replace />} />
              <Route path=":section" element={<PersonalSettingsPage />} />
            </Route>
            <Route
              path="/admin/settings"
              element={
                <RequireAdminRoute>
                  <SettingsLayout area="admin" />
                </RequireAdminRoute>
              }
            >
              <Route index element={<Navigate to="llmgw" replace />} />
              <Route path=":section" element={<AdminSettingsPage />} />
            </Route>
            <Route path="/runs/:runId?" element={<RunsPage />} />
            <Route path="/workspace" element={<WorkspacePage />} />
            <Route path="/feedback" element={<FeedbackPage />} />
            <Route path="/projects" element={<ProjectsPage />} />
            <Route path="/projects/:key" element={<ProjectDetailPage />} />
            <Route path="/issues" element={<Navigate to="/projects" replace />} />
            <Route path="/issues/:key" element={<IssueDetailPage />} />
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
