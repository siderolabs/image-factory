// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

import { vanillaSchematic } from '@mocks/fixtures'
import { apiError, apiPending } from '@mocks/msw/helpers'
import type { Meta, StoryObj } from '@storybook/vue3-vite'
import { expect, waitFor } from 'storybook/test'

import WizardPage from './WizardPage.vue'

/** The wizard keeps its choices in the URL, so each story starts on the route of a step. */
const meta: Meta<typeof WizardPage> = {
  component: WizardPage,
  parameters: {
    layout: 'fullscreen',
  },
  decorators: [() => ({ template: '<div class="h-screen"><story/></div>' })],
}

export default meta
type Story = StoryObj<typeof meta>

export const Start: Story = {}

export const Version: Story = {
  parameters: {
    route: '/?target=metal',
  },
}

export const Platform: Story = {
  parameters: {
    route: '/?target=cloud&version=1.13.4',
  },
}

export const Board: Story = {
  parameters: {
    route: '/?target=sbc&version=1.13.4',
  },
}

export const Architecture: Story = {
  parameters: {
    route: '/?target=metal&version=1.13.4&platform=metal',
  },
}

export const Extensions: Story = {
  parameters: {
    route: '/?target=metal&version=1.13.4&arch=amd64&platform=metal',
  },
}

export const Customization: Story = {
  parameters: {
    route: '/?target=metal&version=1.13.4&arch=amd64&platform=metal&extensions=siderolabs/gvisor',
  },
}

/** Next on the customization step creates the schematic, and the step waits on it. */
export const Creating: Story = {
  parameters: Customization.parameters,
  beforeEach({ msw }) {
    msw.use(apiPending('post', '/schematics'))
  },
  play: async ({ canvas, userEvent }) => {
    // The router reaches the story's route after the first render, so wait for the step before going on from it.
    await canvas.findByRole('heading', { name: 'Customization' })

    // Next is disabled until the step has loaded.
    const next = await canvas.findByRole('button', { name: 'Next' })

    await waitFor(() => expect(next).toBeEnabled())
    await userEvent.click(next)
  },
}

/** A schematic that can't be created leaves the customization step as it was, to change and try again. */
export const CustomizationCreateError: Story = {
  parameters: Customization.parameters,
  beforeEach({ msw }) {
    msw.use(apiError('post', '/schematics', 400, 'invalid extension "siderolabs/gvisor"'))
  },
  play: async ({ canvas, userEvent }) => {
    // The router reaches the story's route after the first render, so wait for the step before going on from it.
    await canvas.findByRole('heading', { name: 'Customization' })

    // Next is disabled until the step has loaded.
    const next = await canvas.findByRole('button', { name: 'Next' })

    await waitFor(() => expect(next).toBeEnabled())
    await userEvent.click(next)
  },
}

/** A final step reached without a schematic, such as from the browser history, creates it itself. */
export const Final: Story = {
  parameters: {
    route:
      '/?target=metal&version=1.13.4&arch=amd64&platform=metal&extensions=siderolabs/gvisor&cmdline-set=true',
  },
}

/** A schematic link restores the choices that the schematic records. */
export const SchematicLink: Story = {
  parameters: {
    route: `/?target=metal&version=1.13.4&arch=amd64&platform=metal&schematic-id=${vanillaSchematic.id}`,
  },
}

export const FinalCreateError: Story = {
  parameters: Final.parameters,
  beforeEach({ msw }) {
    msw.use(apiError('post', '/schematics', 400, 'invalid extension "siderolabs/gvisor"'))
  },
}

export const UnknownSchematic: Story = {
  parameters: {
    route: '/?target=metal&version=1.13.4&arch=amd64&platform=metal&schematic-id=unknown',
  },
}
