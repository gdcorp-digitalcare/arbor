// The environment's chip in the bar: its name always in sight, its colour
// derived from the name (production's and staging's conventional names their
// own, any other a lane by the name's hash), its health a steady dot and word.
import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { Bar } from '../Bar';
import { EnvChip, EnvCrumb, envColourOf } from '../EnvChip';

describe('EnvChip', () => {
  it('the colour by the name: production and staging by convention, others a lane, the same every time', () => {
    expect(['prod', 'Production', 'eu-prod', 'prd', 'live'].map(envColourOf)).toEqual(['prod', 'prod', 'prod', 'prod', 'prod']);
    expect(['staging', 'stage', 'uat', 'preprod'].map(envColourOf)).toEqual(['staging', 'staging', 'staging', 'staging']);
    const local = envColourOf('local');
    expect([1, 2, 4, 5, 7, 8]).toContain(local);
    expect(envColourOf('local')).toBe(local);
    // a name that only contains the word is not production
    expect(envColourOf('product-demo')).not.toBe('prod');
  });

  it('names the environment, with its health as a steady word', () => {
    const { container } = render(<EnvChip name="prod" health={{ tone: 'ok', word: 'Healthy' }} />);
    const chip = container.firstElementChild!;
    expect(chip.getAttribute('data-colour')).toBe('prod');
    expect(chip.getAttribute('title')).toBe('Environment: prod · healthy');
    expect(screen.getByText('prod')).toBeTruthy();
    expect(screen.getByText('Healthy')).toBeTruthy();
  });

  it('sits in the bar beside the refresh indicator, at every level', () => {
    render(<Bar crumbs={[{ label: 'local' }]} you={{ audience: 'employee' }} status={<span>Updated just now</span>} env={<EnvChip name="test" />} />);
    const bar = screen.getByRole('banner');
    expect(bar.textContent).toContain('Updated just now');
    expect(bar.querySelector('[data-colour]')!.textContent).toContain('test');
  });
});

describe('EnvCrumb', () => {
  it('the breadcrumb\'s first crumb: the colour\'s dot, the name, the health when known; named for assistive tech', () => {
    const { container } = render(<EnvCrumb name="prod-eu" health={{ tone: 'warn', word: 'Degraded' }} />);
    const crumb = container.firstElementChild!;
    expect(crumb.getAttribute('data-colour')).toBe('prod');
    expect(crumb.textContent).toBe('Environment prod-euDegraded');
    expect(crumb.getAttribute('title')).toBe('Environment prod-eu, degraded');
  });

  it('the narrow form is the dot alone, an image named for the environment', () => {
    render(<EnvCrumb name="local" dotOnly />);
    expect(screen.getByRole('img', { name: 'Environment local' }).textContent).toBe('');
  });
});
