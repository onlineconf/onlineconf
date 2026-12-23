import * as React from 'react';
import makeStyles from '@mui/styles/makeStyles';
import Alert from '@mui/material/Alert';

import { BannerContext } from './UIConfig';

const useStyles = makeStyles({
	// the text as text: its line breaks kept, a long one scrolled rather
	// than left to push the page away
	message: {
		whiteSpace: 'pre-wrap',
		overflowWrap: 'anywhere',
		maxHeight: '6em',
		overflowY: 'auto',
	},
}, { name: 'Banner' });

interface BannerProps {
	className?: string;
}

// Banner shows every user the message the server holds for them, for as
// long as the page was loaded with one: nothing otherwise.
export default function Banner(props: BannerProps) {
	const classes = useStyles();
	const message = React.useContext(BannerContext);
	if (!message) {
		return null;
	}
	return (
		<Alert severity="warning" square className={props.className}>
			<div className={classes.message}>{message}</div>
		</Alert>
	);
}
