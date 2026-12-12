const platforms = document.querySelector('.platforms');
const shell = document.querySelector('.shell');
const status = document.querySelector('#copy-status');

function updateHint() {
  shell.textContent = platforms.querySelector(':checked').dataset.shell;
  status.textContent = '';
}

// Only guess on load. The two Unix platforms share an installer.
const platform = navigator.userAgentData?.platform || navigator.platform;
const os = /^Mac/i.test(platform) ? 'macos' : /^Linux/i.test(platform) ? 'linux' : 'windows';
platforms.querySelector('[value="' + os + '"]').checked = true;
updateHint();
platforms.addEventListener('change', updateHint);

for (const button of document.querySelectorAll('.command button')) {
  const code = button.parentElement.querySelector('code');
  const label = button.querySelector('span');
  const icon = button.querySelector('use');
  let reset;

  button.hidden = false;
  button.addEventListener('click', async () => {
    clearTimeout(reset);
    try {
      await navigator.clipboard.writeText(code.textContent);
      label.textContent = 'Copied';
      icon.setAttribute('href', '#check');
      status.textContent = 'Install command copied.';
    } catch {
      const range = document.createRange();
      range.selectNodeContents(code);
      const selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
      label.textContent = 'Selected';
      status.textContent = 'Command selected. Use your device’s copy shortcut.';
    }
    reset = setTimeout(() => {
      label.textContent = 'Copy';
      icon.setAttribute('href', '#copy');
      status.textContent = '';
    }, 2200);
  });
}
