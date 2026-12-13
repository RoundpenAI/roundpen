// React 19: inject createRoot for Modal.confirm / Toast / Notification.
import '@douyinfe/semi-ui-19/react19-adapter'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { SemiAppProvider } from './components/SemiAppProvider'
import App from './App'
// Semi components import their own styles. Keep the theme variables explicit.
import '@douyinfe/semi-ui-19/lib/es/_base/base.css'
import './index.css'
import './console.css'

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <SemiAppProvider>
      <App />
    </SemiAppProvider>
  </StrictMode>,
)
