import { checkAccessibility } from './accessibility';
import { admin, expect, logIn, playing, seek, test } from './server';

test('from first start to watching a film', async ({ page, server }) => {
  const errors: string[] = [];
  page.on('pageerror', (e) => errors.push(e.message));
  page.on('console', (m) => /Content.Security.Policy/i.test(m.text()) && errors.push(m.text()));

  await page.goto(server.url);
  await expect(page.getByRole('heading', { name: 'Set up OMGMedia' })).toBeVisible();
  await checkAccessibility(page);
  await page.getByLabel('Name').fill(admin.name);
  await page.getByLabel('Password', { exact: true }).fill(admin.password);
  await page.getByLabel('Password again').fill('something else');
  await page.getByRole('button', { name: 'Create account' }).click();
  await expect(page.getByRole('alert')).toContainText("aren't the same");
  await page.getByLabel('Password again').fill(admin.password);
  await page.getByRole('button', { name: 'Create account' }).click();

  await expect(page.getByRole('heading', { name: 'Add your first library' })).toBeVisible();
  await checkAccessibility(page);
  // Choose the folder by looking for it.
  await page.getByLabel('Folder on the server').fill(server.media.videos.replace(/\/Films$/, ''));
  await page.getByRole('button', { name: 'Browse' }).click();
  const picker = page.getByRole('dialog', { name: 'Choose a folder' });
  await picker.getByRole('button', { name: 'Films' }).click();
  await expect(picker.getByRole('button', { name: 'Harbour' })).toBeVisible();
  await checkAccessibility(page);
  await picker.getByRole('button', { name: 'Use this folder' }).click();
  await expect(page.getByLabel('Folder on the server')).toHaveValue(server.media.videos);
  await page.getByLabel('No, only people who log in here').check();
  await page.getByRole('button', { name: 'Add library' }).click();

  // The count arrives when the scan ends, without reloading.
  await expect(page.getByRole('main').getByRole('link', { name: /Films.*6 videos/ })).toBeVisible();
  await checkAccessibility(page);
  await page.getByRole('main').getByRole('link', { name: /Films/ }).click();
  await page.getByRole('link', { name: /Long Film/ }).click();
  await expect(page.getByRole('heading', { name: 'Long Film' })).toBeVisible();
  await checkAccessibility(page);
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expect.poll(async () => (await playing(page)).time).toBeGreaterThan(1);
  expect((await playing(page)).width).toBe(320);
  expect(errors).toEqual([]);
});

test('a film resumes where it stopped, even after a restart', async ({ page, server }) => {
  await server.prepare(page.request, 'videos');
  await page.goto(server.url);
  await page.getByRole('main').getByRole('link', { name: /Films/ }).click();
  await page.getByRole('link', { name: /Long Film/ }).click();
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expect.poll(async () => (await playing(page)).time).toBeGreaterThan(0.5);

  await seek(page, 0.47);
  await expect.poll(async () => (await playing(page)).time).toBeGreaterThan(40.5);
  await page.keyboard.press('k');
  await expect.poll(async () => (await playing(page)).paused).toBe(true);
  await page.goBack(); // closes the film, not the page
  await expect(page.locator('video')).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Long Film' })).toBeVisible();
  await expect(page.getByRole('button', { name: /Resume from 0:4\d/ })).toBeVisible();

  await server.restart();
  await page.reload();
  await page.getByRole('button', { name: /Resume from 0:4\d/ }).click();
  await expect.poll(async () => (await playing(page)).time).toBeGreaterThan(40);

  // Watching to the end counts as watched.
  await seek(page, 0.985);
  await expect.poll(async () => (await playing(page)).paused).toBe(true);
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(page.getByRole('button', { name: 'Watched', exact: true })).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByRole('button', { name: 'Play', exact: true })).toBeVisible();
});

test('WebM plays', async ({ page, server }) => {
  await server.prepare(page.request, 'videos');
  await page.goto(`${server.url}/search?q=open`);
  await page.getByRole('link', { name: /Open Film/ }).click();
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expect.poll(async () => (await playing(page)).time).toBeGreaterThan(1);
});

test('the controls stay while the mouse is on them', async ({ page, server }) => {
  await server.prepare(page.request, 'videos');
  await page.clock.install(); // the film has its own
  await page.goto(`${server.url}/search?q=long`);
  await page.getByRole('link', { name: /Long Film/ }).click();
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expect.poll(async () => (await playing(page)).time).toBeGreaterThan(0.3);
  const idle = page.locator('.film.idle');
  await page.mouse.move(200, 200);
  await page.clock.fastForward(4000);
  await expect(idle).toHaveCount(1);
  await page.mouse.move(210, 210);
  await expect(idle).toHaveCount(0);
  await page.getByRole('button', { name: 'Quality' }).hover();
  await page.clock.fastForward(4000);
  await page.clock.fastForward(4000);
  await expect(idle).toHaveCount(0);
  await page.mouse.move(210, 210);
  await page.clock.fastForward(4000);
  await expect(idle).toHaveCount(1);
});

test('episodes follow each other', async ({ page, server }) => {
  const { videos } = await server.prepare(page.request, 'videos');
  await page.goto(`${server.url}/library/${videos}/series`);
  await page.getByRole('link', { name: /Harbour/ }).click();
  await page.getByRole('link', { name: /Season 1/ }).click();
  await page.getByRole('main').getByRole('link').filter({ hasText: 'S1 E1' }).click();
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expect(page.getByRole('dialog')).toContainText('S1 E1');
  await expect(page.getByRole('dialog')).toContainText('S1 E2', { timeout: 15_000 });
});

test('music carries on while browsing', async ({ page, server }) => {
  await server.prepare(page.request, 'music');
  await page.goto(server.url);
  await page.getByRole('main').getByRole('link', { name: /Songs/ }).click();
  await page.getByRole('link', { name: /First Album/ }).click();
  await page.getByRole('main').getByRole('button', { name: 'Play', exact: true }).click();
  const bar = page.getByRole('region', { name: 'Now playing' });
  await expect(bar).toContainText('Song 1');
  await checkAccessibility(page);
  await page.getByRole('link', { name: /OMGMedia/ }).click();
  await expect(bar).toContainText('Song 2', { timeout: 15_000 }); // the first has ended
  await bar.getByRole('button', { name: 'Next' }).click();
  await expect(bar).toContainText('Song 3');
  await expect(bar.getByRole('button', { name: 'Next' })).toBeDisabled();
  await bar.getByRole('button', { name: 'Previous' }).click();
  await expect(bar).toContainText('Song 2');
  await bar.getByRole('button', { name: 'Stop' }).click();
  await expect(bar).toHaveCount(0);
});

test('a long list by keyboard, and photos', async ({ page, server }) => {
  const { photos } = await server.prepare(page.request, 'photos');
  await page.goto(`${server.url}/library/${photos}/all`);
  const list = page.getByRole('main').getByRole('list').last();
  await expect(list.getByRole('button').first()).toBeVisible();
  expect(await list.getByRole('listitem').count()).toBeLessThan(120); // not all 230
  await checkAccessibility(page);

  await list.getByRole('button').first().focus();
  await page.keyboard.press('ArrowRight');
  await expect(page.getByRole('button', { name: /Photo 002/ })).toBeFocused();
  await page.keyboard.press('End');
  const last = page.getByRole('button', { name: /Photo 230/ });
  await expect(last).toBeFocused();
  await expect(last).toBeInViewport();

  await page.keyboard.press('Enter');
  const viewer = page.getByRole('dialog', { name: 'Photo 230' });
  await expect.poll(() => viewer.getByRole('img', { name: 'Photo 230' }).evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(160);
  await page.keyboard.press('ArrowLeft');
  await expect(page.getByRole('dialog', { name: 'Photo 229' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(last).toBeInViewport(); // still in the same place
});

test('settings, and what a viewer sees', async ({ page, server, browser }) => {
  await server.prepare(page.request, 'music');
  await page.goto(`${server.url}/settings`);
  await checkAccessibility(page);
  await page.getByRole('button', { name: 'Add a person' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Name').fill('sam');
  await dialog.getByLabel('Password').fill('password2');
  await checkAccessibility(page);
  await dialog.getByRole('button', { name: 'Add person' }).click();
  await expect(page.getByRole('listitem').filter({ hasText: 'sam' })).toContainText('Viewer');

  const context = await browser.newContext();
  const theirs = await context.newPage();
  await theirs.goto(`${server.url}/settings`);
  await theirs.getByLabel('Name').fill('sam');
  await theirs.getByLabel('Password').fill('wrong password');
  await theirs.getByRole('button', { name: 'Log in' }).click();
  await expect(theirs.getByRole('alert')).toContainText('wrong');
  await theirs.getByLabel('Password').fill('password2');
  await theirs.getByRole('button', { name: 'Log in' }).click();
  await expect(theirs.getByText("You're logged in as sam.")).toBeVisible();
  await expect(theirs.getByRole('heading', { name: 'Libraries' })).toHaveCount(0);

  await page.getByRole('button', { name: 'Edit' }).first().click();
  await dialog.getByLabel('Name').fill('Records');
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Records')).not.toHaveCount(0);
  await page.getByRole('listitem').filter({ hasText: 'Records' }).getByRole('button', { name: 'Remove' }).click();
  await dialog.getByRole('button', { name: 'Remove library' }).click();
  await expect(page.getByText('Records')).toHaveCount(0);

  await theirs.getByRole('button', { name: 'Log out' }).click();
  await expect(theirs.getByRole('heading', { name: 'Log in to OMGMedia' })).toBeVisible();
  await checkAccessibility(theirs);
  await context.close();
});

test('logging in keeps the address', async ({ page, server, playwright }) => {
  const request = await playwright.request.newContext();
  const { videos } = await server.prepare(request, 'videos');
  await request.dispose();
  await logIn(page, server);
  await page.context().clearCookies();
  await page.goto(`${server.url}/library/${videos}/folders`);
  await page.getByLabel('Name').fill(admin.name);
  await page.getByLabel('Password').fill(admin.password);
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page.getByRole('heading', { name: 'Films' })).toBeVisible();
  await expect(page).toHaveURL(`${server.url}/library/${videos}/folders`);
});
