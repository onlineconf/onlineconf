import * as React from 'react';
import * as ReactDOM from 'react-dom';
import { act } from 'react-dom/test-utils';
import { ThemeProvider } from '@mui/material/styles';

import createTheme from '../theme';
import { BannerContext } from './UIConfig';
import Banner from './Banner';

const theme = createTheme();
let div: HTMLDivElement;

function show(message?: string) {
	div = document.createElement('div');
	document.body.appendChild(div);
	act(() => {
		ReactDOM.render(
			<ThemeProvider theme={theme}>
				<BannerContext.Provider value={message}>
					<Banner className="placed"/>
				</BannerContext.Provider>
			</ThemeProvider>,
			div,
		);
	});
	return div.querySelector<HTMLElement>('[role="alert"]');
}

afterEach(() => {
	ReactDOM.unmountComponentAtNode(div);
	div.remove();
});

// the declarations the stylesheets hold for a class of the element
function styleOf(element: Element) {
	const declarations: { [property: string]: string } = {};
	for (const sheet of Array.from(document.styleSheets)) {
		for (const rule of Array.from(sheet.cssRules)) {
			if (rule instanceof CSSStyleRule && Array.from(element.classList).some(c => rule.selectorText === '.' + c)) {
				for (const property of Array.from(rule.style)) {
					declarations[property] = rule.style.getPropertyValue(property);
				}
			}
		}
	}
	return declarations;
}

it('shows nothing without a message', () => {
	expect(show()).toBeNull();
	expect(div.textContent).toBe('');
	ReactDOM.unmountComponentAtNode(div);
	div.remove();
	expect(show('')).toBeNull();
	expect(div.textContent).toBe('');
});

it('shows the message as a warning, where it is placed', () => {
	const banner = show('Maintenance tonight at 22:00.');
	expect(banner?.textContent).toBe('Maintenance tonight at 22:00.');
	expect(banner?.className).toMatch(/Warning/);
	expect(banner?.classList.contains('placed')).toBe(true);
});

it('shows the message as the text it is', () => {
	const message = 'Freeze until 9 January.\nUrgent changes: <b>the duty engineer</b>, https://example.com/duty';
	const banner = show(message);
	expect(banner?.textContent).toBe(message);
	// markup is shown, not rendered, and nothing becomes a link
	expect(banner?.querySelector('b')).toBeNull();
	expect(banner?.querySelector('a')).toBeNull();
	// the line break is kept, and a long text scrolls in its place
	const text = Array.from(banner?.querySelectorAll('div') || []).find(e => e.childElementCount === 0 && e.textContent === message);
	expect(text).toBeDefined();
	const style = styleOf(text!);
	expect(style['white-space']).toBe('pre-wrap');
	expect(style['overflow-y']).toBe('auto');
	expect(style['max-height']).toBe('6em');
});
