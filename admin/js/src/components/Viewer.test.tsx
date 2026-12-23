import * as React from 'react';
import * as ReactDOM from 'react-dom';
import { act, Simulate } from 'react-dom/test-utils';
import { ThemeProvider } from '@mui/material/styles';

import '../i18n';
import createTheme from '../theme';
import { IParamNode } from './common';
import Viewer from './Viewer';

jest.mock('../api');

const theme = createTheme();
const onDescribe = jest.fn();
const onEdit = jest.fn();
const onClose = jest.fn();
let div: HTMLDivElement;

const node = (rw: boolean | null): IParamNode => ({
	path: '/a/p', name: 'p', mime: 'application/x-list', data: rw === null ? null : 'x', summary: '', description: '', version: 1, mtime: '2026-12-21 10:00:00',
	rw, notification: 'none', access_modified: false, notification_modified: false, num_children: 0, state: 'leaf',
});

function view(rw: boolean | null) {
	div = document.createElement('div');
	document.body.appendChild(div);
	act(() => {
		ReactDOM.render(
			<ThemeProvider theme={theme}>
				<Viewer param={node(rw)} onDescribe={onDescribe} onEdit={onEdit} onClose={onClose}/>
			</ThemeProvider>,
			div,
		);
	});
}

afterEach(() => {
	ReactDOM.unmountComponentAtNode(div);
	document.body.innerHTML = '';
});

function button(text: string) {
	const b = Array.from(document.body.querySelectorAll<HTMLButtonElement>('.MuiDialog-root button')).find(e => e.textContent === text);
	if (!b) {
		throw new Error(`no button ${text}`);
	}
	return b;
}

const offered = () => [button('Describe').disabled, button('Edit').disabled, button('Close').disabled];

it('offers Describe and Edit with write access', () => {
	view(true);
	expect(offered()).toEqual([false, false, false]);
	act(() => {
		Simulate.click(button('Describe'));
	});
	expect(onDescribe).toHaveBeenCalledTimes(1);
	act(() => {
		Simulate.click(button('Edit'));
	});
	expect(onEdit).toHaveBeenCalledTimes(1);
});

it('offers neither with read access, nor without access', () => {
	view(false);
	expect(offered()).toEqual([true, true, false]);
	ReactDOM.unmountComponentAtNode(div);
	document.body.innerHTML = '';

	view(null);
	expect(offered()).toEqual([true, true, false]);
});
