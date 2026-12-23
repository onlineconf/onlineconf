import * as React from 'react';
import clsx from 'clsx';
import { BrowserRouter, Route } from 'react-router-dom';
import { Theme } from '@mui/material/styles';
import makeStyles from '@mui/styles/makeStyles';
import CssBaseline from '@mui/material/CssBaseline';

import ErrorContext from './components/ErrorContext';
import { WhoAmIProvider } from './components/WhoAmIContext';
import UIConfigProvider, { PaletteType } from './components/UIConfig';
import Banner from './components/Banner';
import TopBar from './components/TopBar';
import LeftMenu, { leftMenuWidth } from './components/LeftMenu';
import ConfigTree from './components/ConfigTree';
import Servers from './components/Servers';
import Access from './components/Access';
import ErrorSnackbar from './components/ErrorSnackbar';
import GlobalLog from './components/GlobalLog';


// The height of the top bar at each breakpoint, as the offset of what
// sticks right below it.
function belowTopBar(toolbar: object): Record<string, unknown> {
	const offsets: Record<string, unknown> = {};
	for (const [ key, value ] of Object.entries(toolbar)) {
		if (key === 'minHeight') {
			offsets.top = value;
		} else if (typeof value === 'object' && value !== null) {
			offsets[key] = belowTopBar(value);
		}
	}
	return offsets;
}

const useStyles = makeStyles((theme: Theme) => ({
	root: {
		['--left-menu-width' as never]: '0px',
	},
	menu: {
		width: leftMenuWidth,
	},
	main: {
		overflow: 'hidden',
		transition: theme.transitions.create('margin', {
			easing: theme.transitions.easing.sharp,
			duration: theme.transitions.duration.leavingScreen,
		}),
		'&$menuSliding .tree-value-column': {
			transition: theme.transitions.create('width', {
				easing: theme.transitions.easing.sharp,
				duration: theme.transitions.duration.leavingScreen,
			}),
		},
	},
	mainShift: {
		transition: theme.transitions.create('margin', {
			easing: theme.transitions.easing.easeOut,
			duration: theme.transitions.duration.enteringScreen,
		}),
		'&$menuSliding .tree-value-column': {
			transition: theme.transitions.create('width', {
				easing: theme.transitions.easing.easeOut,
				duration: theme.transitions.duration.enteringScreen,
			}),
		},
		[theme.breakpoints.up('md')]: {
			marginLeft: leftMenuWidth,
			['--left-menu-width' as never]: `${leftMenuWidth}px`,
		},
	},
	menuSliding: {},
	// The banner stays in view under the top bar and moves aside with the
	// left menu as the page does. It is not inside the page, whose
	// overflow would keep it from sticking, nor inside the top bar, which
	// would then grow over the left menu.
	banner: {
		position: 'sticky',
		zIndex: theme.zIndex.appBar - 2,
		...belowTopBar(theme.mixins.toolbar),
		transition: theme.transitions.create('margin', {
			easing: theme.transitions.easing.sharp,
			duration: theme.transitions.duration.leavingScreen,
		}),
	},
	bannerShift: {
		transition: theme.transitions.create('margin', {
			easing: theme.transitions.easing.easeOut,
			duration: theme.transitions.duration.enteringScreen,
		}),
		[theme.breakpoints.up('md')]: {
			marginLeft: leftMenuWidth,
		},
	},
}), { name: 'App' });

interface AppRootProps {
	error?: unknown;
	onError(error: unknown): void;
	paletteType: PaletteType;
	onChangePaletteType(value: PaletteType): void;
}

function AppRoot(props: AppRootProps) {
	const classes = useStyles();
	const { onError } = props;

	const [ menu, setMenu ] = React.useState(false);
	const [ menuSliding, setMenuSliding ] = React.useState(false);
	const [ search, setSearch ] = React.useState('');
	const [ searching, setSearching ] = React.useState(false);

	return (
		<React.Fragment>
			<CssBaseline/>
			<BrowserRouter>
				<div className={classes.root}>
					<TopBar onMenu={() => { setMenu(m => !m); setMenuSliding(true) }} onSearch={setSearch} searching={searching}/>
					<LeftMenu
						open={menu}
						onClose={() => { setMenu(false); setMenuSliding(true) }}
						onSlideEnd={() => setMenuSliding(false)}
						paletteType={props.paletteType}
						onChangePaletteType={props.onChangePaletteType}
					/>
					<Banner className={clsx(classes.banner, menu && classes.bannerShift)}/>
					<main className={clsx(classes.main, menu && classes.mainShift, menuSliding && classes.menuSliding)}>
						<Route exact path="/" render={props => <ConfigTree {...props} search={search} onSearching={setSearching} onError={onError}/>}/>
						<Route exact path="/history/" render={props => <GlobalLog {...props} onError={onError}/>}/>
						<Route exact path="/server/" render={props => <Servers {...props} onError={onError}/>}/>
						<Route exact path="/access-group/" render={props => <Access {...props} onError={onError}/>}/>
					</main>
				</div>
			</BrowserRouter>
			<ErrorSnackbar error={props.error}/>
		</React.Fragment>
	);
}

export default function App() {
	const [ error, setError ] = React.useState<unknown>();

	const [ paletteType, setPaletteType ] = React.useState<PaletteType>(() => {
		const value = window.localStorage.getItem('paletteType');
		return value === 'light' || value === 'dark' ? value : 'system';
	});
	const onChangePaletteType = (paletteType: PaletteType) => {
		setPaletteType(paletteType);
		window.localStorage.setItem('paletteType', paletteType);
	};

	return (
		<ErrorContext.Provider value={setError}>
			<WhoAmIProvider>
				<UIConfigProvider onError={setError} paletteType={paletteType}>
					<AppRoot error={error} onError={setError} paletteType={paletteType} onChangePaletteType={onChangePaletteType}/>
				</UIConfigProvider>
			</WhoAmIProvider>
		</ErrorContext.Provider>
	);
}
