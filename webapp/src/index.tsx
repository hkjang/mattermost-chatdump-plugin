// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React from 'react';
import manifest from 'manifest';
import type {Store} from 'redux';

import type {Channel} from '@mattermost/types/channels';
import type {GlobalState} from '@mattermost/types/store';

import type {PluginRegistry} from 'types/mattermost-webapp';

type ExportSettings = {
    enabled: boolean;
    max_weeks: number;
    default_weeks: number;
    allowed_formats: string[];
    default_format: string;
};

type ExtendedState = GlobalState & {
    entities: {
        channels: {
            channels: Record<string, Channel>;
            currentChannelId: string;
        };
        general: {
            config: Record<string, string>;
        };
    };
};

export default class Plugin {
    public async initialize(registry: PluginRegistry, store: Store<GlobalState>) {
        registry.registerChannelHeaderButtonAction(
            React.createElement('i', {className: 'icon icon-download-outline'}),
            () => {
                void this.handleChannelExport(store);
            },
            'Export channel history',
            'Download recent DM or channel history',
        );
    }

    private async handleChannelExport(store: Store<GlobalState>) {
        const state = store.getState() as ExtendedState;
        const channel = this.getCurrentChannel(state);
        if (!channel) {
            window.alert('No channel is currently selected.');
            return;
        }

        if (!['D', 'O', 'P'].includes(channel.type)) {
            window.alert('Only direct messages and standard channels can be exported.');
            return;
        }

        const siteUrl = this.getSiteUrl(state);
        const settings = await this.fetchExportSettings(siteUrl);
        if (!settings) {
            return;
        }

        if (!settings.enabled) {
            window.alert('Chat export is currently disabled by the administrator.');
            return;
        }

        const weeksInput = window.prompt(
            `Export the most recent how many weeks? (1-${settings.max_weeks})`,
            String(settings.default_weeks),
        );
        if (weeksInput === null) {
            return;
        }

        const weeks = Number.parseInt(weeksInput, 10);
        if (Number.isNaN(weeks) || weeks < 1 || weeks > settings.max_weeks) {
            window.alert(`Please enter a whole number between 1 and ${settings.max_weeks}.`);
            return;
        }

        const formatInput = window.prompt(
            `Choose an export format: ${settings.allowed_formats.join(', ')}`,
            settings.default_format,
        );
        if (formatInput === null) {
            return;
        }

        const format = formatInput.trim().toLowerCase();
        if (!settings.allowed_formats.includes(format)) {
            window.alert(`Allowed formats: ${settings.allowed_formats.join(', ')}`);
            return;
        }

        await this.downloadExport(siteUrl, channel, weeks, format);
    }

    private getCurrentChannel(state: ExtendedState): Channel | undefined {
        const currentChannelId = state.entities.channels.currentChannelId;
        return state.entities.channels.channels[currentChannelId];
    }

    private getSiteUrl(state: ExtendedState): string {
        return state.entities.general.config.SiteURL || window.location.origin;
    }

    private buildPluginUrl(siteUrl: string, path: string): string {
        return `${siteUrl.replace(/\/+$/, '')}/plugins/${manifest.id}${path}`;
    }

    private async fetchExportSettings(siteUrl: string): Promise<ExportSettings | null> {
        try {
            const response = await fetch(this.buildPluginUrl(siteUrl, '/api/v1/export/settings'), {
                credentials: 'same-origin',
            });
            if (!response.ok) {
                throw new Error(await response.text());
            }

            return await response.json() as ExportSettings;
        } catch (error) {
            const message = error instanceof Error ? error.message : 'Unable to load export settings.';
            window.alert(message);
            return null;
        }
    }

    private async downloadExport(siteUrl: string, channel: Channel, weeks: number, format: string) {
        const url = new URL(this.buildPluginUrl(siteUrl, '/api/v1/export/download'));
        url.searchParams.set('channel_id', channel.id);
        url.searchParams.set('weeks', String(weeks));
        url.searchParams.set('format', format);

        try {
            const response = await fetch(url.toString(), {
                credentials: 'same-origin',
            });
            if (!response.ok) {
                throw new Error(await response.text());
            }

            const blob = await response.blob();
            const objectUrl = window.URL.createObjectURL(blob);
            const anchor = document.createElement('a');
            anchor.href = objectUrl;
            anchor.download = this.getDownloadFileName(response, channel, weeks, format);
            document.body.appendChild(anchor);
            anchor.click();
            anchor.remove();
            window.URL.revokeObjectURL(objectUrl);
        } catch (error) {
            const message = error instanceof Error ? error.message : 'Unable to download the export.';
            window.alert(message);
        }
    }

    private getDownloadFileName(response: Response, channel: Channel, weeks: number, format: string): string {
        const disposition = response.headers.get('Content-Disposition') || '';
        const utf8Match = disposition.match(/filename\*=UTF-8''([^;]+)/i);
        if (utf8Match) {
            return decodeURIComponent(utf8Match[1]);
        }

        const simpleMatch = disposition.match(/filename=\"?([^\";]+)\"?/i);
        if (simpleMatch) {
            return simpleMatch[1];
        }

        const label = (channel.display_name || channel.name || 'conversation').
            toLowerCase().
            replace(/[^a-z0-9]+/g, '-').
            replace(/^-+|-+$/g, '') || 'conversation';

        return `chatdump_${label}_${weeks}w.${format}`;
    }
}

declare global {
    interface Window {
        registerPlugin(pluginId: string, plugin: Plugin): void;
    }
}

window.registerPlugin(manifest.id, new Plugin());
