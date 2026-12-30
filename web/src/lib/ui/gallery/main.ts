import { mount } from 'svelte';
import '../../../styles/tokens.css';
import Gallery from './Gallery.svelte';

mount(Gallery, { target: document.getElementById('gallery-app')! });
