import { createRoot } from 'react-dom/client';
import { Gallery } from './Gallery';
import '../src/palette.css';
import '../src/theme.css';
import '../src/controls.css';
import '../src/data.css';
import '../src/detail.css';
import './gallery.css';

createRoot(document.getElementById('root')!).render(<Gallery />);
