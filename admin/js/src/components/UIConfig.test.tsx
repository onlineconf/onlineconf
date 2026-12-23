import * as React from 'react';
import * as ReactDOM from 'react-dom';
import { act } from 'react-dom/test-utils';

import * as API from '../api';
import UIConfigProvider, { PaletteType } from './UIConfig';
import Banner from './Banner';

jest.mock('../api');
const api = API as jest.Mocked<typeof API>;

const onError = jest.fn();
let div: HTMLDivElement;

async function load(config: Promise<API.UIConfig>, paletteType: PaletteType = 'light') {
	api.getUIConfig.mockReturnValue(config);
	div = document.createElement('div');
	document.body.appendChild(div);
	await render(paletteType);
}

async function render(paletteType: PaletteType) {
	await act(async () => {
		ReactDOM.render(
			<UIConfigProvider onError={onError} paletteType={paletteType}>
				<Banner/>
			</UIConfigProvider>,
			div,
		);
	});
}

const banner = () => div.querySelector<HTMLElement>('[role="alert"]');

afterEach(() => {
	jest.useRealTimers();
	ReactDOM.unmountComponentAtNode(div);
	div.remove();
});

it('hands the banner of /ui-config to the banner', async () => {
	await load(Promise.resolve({ encryption: { enabled: false }, banner: 'Freeze until 9 January.' }));
	expect(banner()?.textContent).toBe('Freeze until 9 January.');
	expect(onError).not.toHaveBeenCalled();
});

it('shows no banner when /ui-config holds none, and none before it answers', async () => {
	await load(Promise.resolve({ encryption: { enabled: true } }));
	expect(banner()).toBeNull();
	ReactDOM.unmountComponentAtNode(div);
	div.remove();

	let answer: (config: API.UIConfig) => void = () => undefined;
	await load(new Promise<API.UIConfig>(resolve => { answer = resolve }));
	expect(banner()).toBeNull();
	await act(async () => {
		answer({ encryption: { enabled: true }, banner: 'late' });
	});
	expect(banner()?.textContent).toBe('late');
});

it('shows no banner when /ui-config fails', async () => {
	const failure = new Error('Request failed with status code 500');
	await load(Promise.reject(failure));
	expect(banner()).toBeNull();
	expect(onError).toHaveBeenCalledWith(failure);
});

it('asks once, when the page is loaded', async () => {
	jest.useFakeTimers();
	await load(Promise.resolve({ encryption: { enabled: false }, banner: 'first' }));
	expect(api.getUIConfig).toHaveBeenCalledTimes(1);
	// whatever the server holds by now
	api.getUIConfig.mockResolvedValue({ encryption: { enabled: false }, banner: 'second' });

	// not as time passes
	await act(async () => {
		jest.advanceTimersByTime(24 * 60 * 60 * 1000);
	});
	// not when the tab is left and becomes active again
	let visibility = 'hidden';
	Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => visibility });
	await act(async () => {
		document.dispatchEvent(new Event('visibilitychange'));
		window.dispatchEvent(new Event('blur'));
		visibility = 'visible';
		document.dispatchEvent(new Event('visibilitychange'));
		window.dispatchEvent(new Event('focus'));
		window.dispatchEvent(new Event('pageshow'));
		window.dispatchEvent(new Event('online'));
	});
	// not when the page is drawn again
	await render('dark');

	expect(api.getUIConfig).toHaveBeenCalledTimes(1);
	expect(banner()?.textContent).toBe('first');
	delete (document as { visibilityState?: unknown }).visibilityState;
});
