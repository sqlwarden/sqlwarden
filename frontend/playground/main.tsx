import { createRoot } from 'react-dom/client'
import Playground from './Playground'
import './playground.css'

const root = document.getElementById('app')
if (!root) throw new Error('Missing playground root element')

createRoot(root).render(<Playground />)
