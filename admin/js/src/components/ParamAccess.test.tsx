import * as React from 'react';
import * as ReactDOM from 'react-dom';
import { act, Simulate } from 'react-dom/test-utils';
import { ThemeProvider } from '@mui/material/styles';

import '../i18n';
import createTheme from '../theme';
import * as API from '../api';
import ErrorContext from './ErrorContext';
import ParamAccess from './ParamAccess';

jest.mock('../api');
const api = API as jest.Mocked<typeof API>;

const theme = createTheme();
const refusal = Object.assign(new Error('Request failed with status code 403'), { response: { status: 403, data: { error: 'Forbidden', message: 'Forbidden' } } });
const noop = () => undefined;

// reports an error to the user
const report = jest.fn();
// the callback the dialog is given for an error: it reports it and closes
// the dialog
const onDialogError = jest.fn();
let div: HTMLDivElement;

async function open(access: Promise<API.ParamAccessGroup[]>) {
	api.getParamAccess.mockReturnValue(access);
	div = document.createElement('div');
	document.body.appendChild(div);
	await act(async () => {
		ReactDOM.render(
			<ThemeProvider theme={theme}>
				<ErrorContext.Provider value={report}>
					<ParamAccess path="/a/p" onClose={noop} onLoaded={noop} onError={onDialogError}/>
				</ErrorContext.Provider>
			</ThemeProvider>,
			div,
		);
	});
}

const granted = () => open(Promise.resolve([{ group: 'g', overridden: true, rw: true }]));

afterEach(() => {
	ReactDOM.unmountComponentAtNode(div);
	document.body.innerHTML = '';
});

const dialog = () => document.body.querySelector<HTMLElement>('.MuiDialog-root');

function button(text: string) {
	const b = Array.from(dialog()?.querySelectorAll<HTMLButtonElement>('button') || []).find(e => e.textContent === text);
	if (!b) {
		throw new Error(`no button ${text}`);
	}
	return b;
}

const override = () => dialog()?.querySelector<HTMLInputElement>('input[type="checkbox"]');
// which of the three rights is shown as the one in force
const inForce = () => ['NO', 'RO', 'RW'].filter(text => /contained/.test(button(text).className));

it('shows a right the server accepted', async () => {
	await granted();
	expect(inForce()).toEqual(['RW']);
	api.postParamAccess.mockResolvedValue({ group: 'g', overridden: true, rw: false });
	await act(async () => {
		Simulate.click(button('RO'));
	});
	expect(api.postParamAccess).toHaveBeenCalledWith('/a/p', 'g', false);
	expect(inForce()).toEqual(['RO']);
	expect(report).not.toHaveBeenCalled();
	expect(onDialogError).not.toHaveBeenCalled();
});

it('reports a right the server refused, and stays open with the right as it was', async () => {
	await granted();
	api.postParamAccess.mockRejectedValue(refusal);
	await act(async () => {
		Simulate.click(button('RO'));
	});
	expect(api.postParamAccess).toHaveBeenCalledWith('/a/p', 'g', false);
	expect(report).toHaveBeenCalledTimes(1);
	expect(report).toHaveBeenLastCalledWith(refusal);
	expect(onDialogError).not.toHaveBeenCalled();
	expect(dialog()).not.toBeNull();
	expect(inForce()).toEqual(['RW']);
});

it('reports a reset the server refused, and stays open with the right as it was', async () => {
	await granted();
	api.deleteParamAccess.mockRejectedValue(refusal);
	await act(async () => {
		const box = override();
		box!.checked = false;
		Simulate.change(box!);
	});
	expect(api.deleteParamAccess).toHaveBeenCalledWith('/a/p', 'g');
	expect(report).toHaveBeenCalledTimes(1);
	expect(report).toHaveBeenLastCalledWith(refusal);
	expect(onDialogError).not.toHaveBeenCalled();
	expect(override()?.checked).toBe(true);
	expect(inForce()).toEqual(['RW']);
});

it('leaves a failed load to the callback that closes the dialog', async () => {
	await open(Promise.reject(refusal));
	expect(onDialogError).toHaveBeenCalledWith(refusal);
	expect(report).not.toHaveBeenCalled();
});
