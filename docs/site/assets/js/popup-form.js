document.addEventListener("DOMContentLoaded", function () {
  function formatPhone(value) {
    // Accept ten local digits, or a full number starting with +7, 7 or 8.
    const number = value.replace(/[\s()-]/g, '');
    const match = /^(?:\+7|[78])?(\d{3})(\d{3})(\d{2})(\d{2})$/.exec(number);
    return match ? `+7 (${match[1]}) ${match[2]}-${match[3]}-${match[4]}` : '';
  }

  function readCookie(name) {
    const prefix = name + '=';
    const cookie = document.cookie.split('; ').find(item => item.startsWith(prefix));
    if (!cookie) return '';
    try {
      return decodeURIComponent(cookie.slice(prefix.length));
    } catch {
      // A malformed tracking cookie must not prevent submission.
      return '';
    }
  }

  class PopupForm {
    constructor(wrapper) {
      this.wrapper = wrapper;
      this.modalAttr = this.wrapper.dataset.modalWindow;
      this.intro = this.wrapper.querySelector('[data-header-form]');
      this.closeBtn = this.wrapper.querySelector('[data-close-btn]')
      this.closeBg = this.wrapper.querySelector('[data-close-bg]');
      this.success = this.wrapper.querySelector('[data-success-message]');
      this.error = this.wrapper.querySelector('[data-error-message]');
      this.initializeOpenModalButton();
      this.closeBtn.addEventListener('click', this.closeModal.bind(this));
      this.closeBg.addEventListener('click', this.closeModal.bind(this));

      this.wpForm = this.wrapper.querySelector('[data-wp-form]');
      if (this.wpForm) return;

      this.form = this.wrapper.querySelector('[data-form]');
      this.form.addEventListener('submit', this.submitForm.bind(this));
      this.initializeContacts();
    }

    initializeContacts() {
      const preferred = this.wrapper.querySelector('[name="preferred_contact"]');
      if (!preferred) return;

      const choices = Array.from(this.wrapper.querySelectorAll('.checkboxes > input[type="checkbox"]'));
      const telegram = this.wrapper.querySelector('[name="telegram_id"]');
      const update = () => {
        const selected = choices.filter(choice => choice.checked).map(choice => choice.value);
        preferred.value = selected.join(',');
        if (telegram) {
          const show = selected.includes('telegram');
          telegram.style.display = show ? 'block' : 'none';
          if (!show) telegram.value = '';
        }
      };
      choices.forEach(choice => choice.addEventListener('change', update));
      update();
    }

    initializeOpenModalButton() {
      const openButtons = document.querySelectorAll(`[data-open-modal="${this.modalAttr}"]`);
      openButtons.forEach(button => {
        button.addEventListener('click', this.openModal.bind(this));
      })

      // A button inside the island is not printed by this template and cannot
      // carry a foreign attribute: the island reports a press with a bubbling
      // event. The sweep above collects buttons once at load and would miss it.
      document.addEventListener(`ik:${this.modalAttr}`, this.openModal.bind(this));
    }

    async loadWpForm() {
      this.formRequest?.abort();
      this.formRequest = new AbortController();
      const { signal } = this.formRequest;
      const { wpForm: type, loading, loadError, retry } = this.wpForm.dataset;
      this.wpForm.textContent = loading;

      try {
        const response = await fetch('/wp-admin/admin-ajax.php', {
          method: 'POST',
          body: new URLSearchParams({
            action: 'get_popup_content',
            popup_name: type,
            popup_args: '{}',
          }),
          signal,
        });
        if (!response.ok) throw new Error('Form unavailable');
        const { success, data } = await response.json();
        if (signal.aborted) return;

        // WordPress supplies the markup and a fresh submission token on each opening.
        const template = document.createElement('template');
        template.innerHTML = data?.html || '';
        const form = template.content.querySelector('form[data-smoothie-form]');
        if (!success || !form?.classList.contains(type) || !form.elements.smoothie_token?.value) {
          throw new Error('Invalid WordPress form');
        }
        if (this.modalAttr === 'request_access') this.prepareTrial(form);

        this.wpForm.replaceChildren(template.content);
        this.initializeContacts();
        this.initializeWpForm(form, signal);
        if (type === 'callback') document.dispatchEvent(new Event('docs:callback-open'));
      } catch {
        if (signal.aborted) return;
        const button = document.createElement('button');
        button.type = 'button';
        button.textContent = retry;
        button.addEventListener('click', () => this.loadWpForm());
        this.wpForm.replaceChildren(loadError, ' ', button);
      }
    }

    prepareTrial(form) {
      // Smoothie routes trial requests as demo, but the documentation keeps its own fields.
      const trial = this.intro.querySelector('[data-trial]');
      const popup = form.closest('.popup');
      popup.querySelector('.popup__title').textContent = trial.dataset.title;
      popup.querySelector('.popup__text').textContent = trial.dataset.description;
      form.elements.task?.closest('.form-field')?.remove();
      form.elements.company.required = false;
      form.elements.company.placeholder = form.elements.company.placeholder.replace(/\s*\*$/, '');
      for (const input of form.querySelectorAll('input[placeholder]:not([name="_hp"])')) {
        input.setAttribute('aria-label', input.placeholder);
      }
      if (!form.elements.consent_trial_period) {
        form.elements.consent_personal.closest('.form-consent').after(trial.content.cloneNode(true));
      }
      form.elements.consent_trial_period.required = true;
    }

    initializeWpForm(form, signal) {
      const submit = form.querySelector('[type="submit"]');
      const email = form.elements.email;
      const phone = form.elements.phone;
      phone.addEventListener('blur', () => {
        const formatted = formatPhone(phone.value);
        if (formatted) phone.value = formatted;
      });

      // Match Smoothie's email validation on submit, including its temporary error state.
      const emailPattern = /^(([^<>()[\]\\.,;:\s@"]+(\.[^<>()[\]\\.,;:\s@"]+)*)|.(".+"))@((\[[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\])|(([a-zA-Z\-0-9]+\.)+[a-zA-Z]{2,}))$/;
      let emailErrorTimer;
      form.elements.referer_url.value = location.origin + location.pathname;

      const task = form.elements.task;
      const counter = form.querySelector('.form-char-counter');
      const required = form.querySelectorAll('[required]');
      let sending = false;
      const update = () => {
        if (counter && task) counter.textContent = task.value.length + '/' + task.maxLength;
        submit.disabled = sending || !formatPhone(phone.value) || Array.from(required).some(
          input => input.type === 'checkbox' ? !input.checked : !input.value.trim()
        );
      };
      form.addEventListener('input', update);
      form.addEventListener('change', update);
      update();

      form.addEventListener('submit', async event => {
        event.preventDefault();
        update();
        if (submit.disabled) return;
        if (!emailPattern.test(email.value.toLowerCase())) {
          email.classList.add('error');
          email.setAttribute('aria-invalid', 'true');
          clearTimeout(emailErrorTimer);
          emailErrorTimer = setTimeout(() => {
            email.classList.remove('error');
            email.removeAttribute('aria-invalid');
          }, 2000);
          return;
        }
        sending = true;
        update();

        try {
          const body = new FormData(form);
          body.set('action', 'smoothie_form_handler');
          body.set('phone', formatPhone(phone.value));
          const params = new URLSearchParams(location.search);
          for (const key of ['utm_source', 'utm_medium', 'utm_campaign', 'utm_term', 'utm_content']) {
            const value = params.has('utm_source') ? params.get(key) : readCookie('at_' + key);
            if (value) body.set(key, value);
          }

          const response = await fetch('/wp-admin/admin-ajax.php', { method: 'POST', body });
          const result = await response.json();
          if (response.ok && result.success) {
            if (this.wpForm.dataset.wpForm === 'callback') {
              // A confirmed submission still counts if the user closed the modal while waiting.
              document.dispatchEvent(new CustomEvent('docs:callback-success', {
                detail: { type: result.data?.type },
              }));
            }
            if (!signal.aborted) this.successSubmit();
          } else if (!signal.aborted) {
            this.errorSubmit();
          }
        } catch {
          if (!signal.aborted) this.errorSubmit();
        }
      });
    }

    submitForm(e) {
      e.preventDefault();

      const FormData = this.serializeData();

      // Default Source - Site
      const source_id = 'UC_GAZF8L';

      const modalAttr = this.wrapper.dataset.modalWindow;

      // Default Assigned by - Anna Saprykina
      const default_assigned_by_id = 7;

      // Assigned by for particular forms
      const assigned_by_id_by_form = {
        'request_access': 937,
      };

      const assigned_by_id = assigned_by_id_by_form[modalAttr] || default_assigned_by_id;

      const bitrixFields = {
        fields: {
          'ASSIGNED_BY_ID': assigned_by_id,
          'SOURCE_ID': source_id,
          'TITLE': '',
        }
      }

      const isEn = FormData.language === 'en' || document.documentElement.lang === 'en';

      if (isEn) {
        const formTypeLabelsEn = {
          'request_access': 'free trial',
          'request_callback': 'callback',
          'request_education': 'training',
          'request_demo': 'demo',
          'get_a_report': 'report',
          'become_a_partner': 'partnership'
        };

        const label = formTypeLabelsEn[modalAttr] ? formTypeLabelsEn[modalAttr] + ' ' : '';
        const reqType = label ? label + 'request' : 'request';

        if (FormData.company) {
          bitrixFields.fields['TITLE'] = `${FormData.company} - ${reqType} from Deckhouse website`;
        } else {
          bitrixFields.fields['TITLE'] = `${reqType.charAt(0).toUpperCase() + reqType.slice(1)} from Deckhouse website`;
        }
      } else {
        const formTypeLabelsRu = {
          'request_access': 'бесплатного триала',
          'request_callback': 'обратного звонка',
          'request_education': 'обучения',
          'request_demo': 'демо',
          'get_a_report': 'отчета',
          'become_a_partner': 'партнерства'
        };

        const label = formTypeLabelsRu[modalAttr] ? ' ' + formTypeLabelsRu[modalAttr] : '';

        if (FormData.company) {
          bitrixFields.fields['TITLE'] = FormData.company + ' - запрос' + label + ' с сайта Deckhouse';
        } else {
          bitrixFields.fields['TITLE'] = 'Запрос' + label + ' с сайта Deckhouse';
        }
      }

      if (FormData.name) {
        bitrixFields.fields['NAME'] = FormData.name;
      }

      if (FormData.email) {
        bitrixFields.fields['EMAIL'] = [
          {
            'VALUE': FormData.email,
            'VALUE_TYPE': 'WORK',
          }
        ]
      }

      if (FormData.phone) {
        bitrixFields.fields['PHONE'] = [
          {
            'VALUE': FormData.phone,
            'VALUE_TYPE': 'WORK',
          }
        ]
      }

      if (FormData.position) {
        bitrixFields.fields['POST'] = FormData.position;
      }

      if (FormData.preferred_contact) {
        bitrixFields.fields['COMMENTS'] = `Предпочтительный вид связи: ${FormData.preferred_contact}`;
        if (FormData.preferred_contact.split(',').includes('telegram') && FormData.telegram_id) {
          bitrixFields.fields['COMMENTS'] += `. Telegram ID: ${FormData.telegram_id}`;
          bitrixFields.fields['IM'] = [
            {
              'VALUE': FormData.telegram_id,
              'VALUE_TYPE': 'TELEGRAM'
            }
          ]
        }
      }

      if (FormData.referer_url) {
        const params = FormData.referer_url.indexOf('?');
        bitrixFields.fields['SOURCE_DESCRIPTION'] = params !== -1 ? FormData.referer_url.substring(0, params) : FormData.referer_url;
      }

      const query = {};
      const parts = new URL(FormData.referer_url).searchParams;

      parts.forEach((value, key) => {
        if (key.startsWith('utm_')) {
          query[key] = value;
        }
      })

      if (query.utm_campaign) {
        bitrixFields.fields['UTM_CAMPAIGN'] = query.utm_campaign;
      }

      if (query.utm_medium) {
        bitrixFields.fields['UTM_MEDIUM'] = query.utm_medium;
      }

      if (query.utm_source) {
        bitrixFields.fields['UTM_SOURCE'] = query.utm_source;
      }

      if (query.utm_term) {
        bitrixFields.fields['UTM_TERM'] = query.utm_term;
      }

      function createCookie(name, value, days) {
        const date = new Date(Date.now() + (days * 24 * 60 * 60 * 1000));
        const expires = 'expires=' + date.toUTCString();
        document.cookie = name + '=' + encodeURIComponent(value) + ';' + expires + ';path=/';
      }

      const utmAccepted = ['utm_campaign', 'utm_medium', 'utm_source', 'utm_term'];
      utmAccepted.forEach(param => {
        if (query[param]) {
          if (!document.cookie.includes(param + '=')) {
            createCookie(param, query[param], 28);
          }
        } else {
          createCookie(param, '', -1);
        }
      })

      function themeFormValidation(data) {
        const spamPattern = /(\b(SELECT|INSERT|UPDATE|DELETE|DROP|CASE|WHEN|SLEEP|--|\|\||OR|AND|CHR\()\b)/i;

        function checkingValue(value) {
          if (!value) return false;

          if (typeof value === 'string') {
            return spamPattern.test(value);
          }

          if (typeof value === 'number') {
            return spamPattern.test(value.toString());
          }

          if (Array.isArray(value)) {
            return value.some(checkingValue);
          }

          if (typeof value === 'object' && value !== null) {
            return Object.values(value).some(checkingValue);
          }

          return false;
        }

        return checkingValue(data);
      }

      let isSpam = false;

      for (const fieldsValue in bitrixFields.fields) {
        if (themeFormValidation(bitrixFields.fields[fieldsValue])) {
          isSpam = true;
          break;
        }
      }

      if (!isSpam) {
        const url = 'https://crm.flant.ru/rest/933/2ml8c186r7d7jgud/crm.lead.add.json';

        fetch(url, {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json;charset=utf-8',
            Accept: "application/json",
          },
          body: JSON.stringify(bitrixFields)
        })
          .then(res => {
            if (res.ok) {
              this.downloadFile();
              this.successSubmit();
            } else {
              this.errorSubmit();
            }
          })
      } else {
        this.errorSubmit();
      }
    }

    serializeData() {
      let data = new FormData(this.form);
      let serializedData = Object.fromEntries(data.entries());
      serializedData.referer_url = window.location.href;
      return serializedData;
    }

    successSubmit() {
      this.intro.style.display = 'none';
      this.success.style.display = 'block';
    }

    errorSubmit() {
      this.intro.style.display = 'none';
      this.error.style.display = 'block';
    }

    openModal(e) {
      e.preventDefault();
      if (this.wpForm && this.wrapper.style.display === 'flex') return;
      this.wrapper.style.display = 'flex';
      document.body.classList.add('modal-opened');
      if (this.wpForm) this.loadWpForm();

      // One listener for the whole lifetime, not a new one per opening.
      // .bind() returns a new function each time, so there was nothing to
      // remove the previous one with and they piled up. The modal used to open
      // only from a link in the header; now the island's event opens it too, so
      // they would pile up faster.
      if (!this.escapeHandler) {
        this.escapeHandler = this.closeModalOnEscape.bind(this);
      }
      document.addEventListener('keydown', this.escapeHandler);
    }

    closeModal(e) {
      e.preventDefault();
      this.hideModal();
    }

    closeModalOnEscape(e) {
      if (e.key === 'Escape') {
        this.hideModal();
      }
    }

    hideModal() {
      if (this.wpForm) {
        this.formRequest.abort();
        this.wpForm.replaceChildren();
      }
      this.wrapper.style.display = 'none';
      this.intro.style.display = 'block';
      this.success.style.display = 'none';
      this.error.style.display = 'none';
      document.body.classList.remove('modal-opened');
      if (this.escapeHandler) {
        document.removeEventListener('keydown', this.escapeHandler);
      }
    }

    downloadFile() {
      if (!this.form.hasAttribute('data-download-file')) return

      const fileName = this.form.getAttribute('data-download-file');
      const downloadFileButton = this.success.querySelector('button.button');
      const a = document.createElement('a')

      a.href = `/reports/pci_ssc_reports_files/${fileName}`;
      a.download = fileName;
      a.click();

      downloadFileButton.addEventListener('click', () => {
        a.click();
      })
    }
  }

  const wrapper = document.querySelectorAll('[data-modal-window]');

  wrapper.forEach(item => {
    new PopupForm(item);
  })
})

document.addEventListener("DOMContentLoaded", function () {
  const forms = document.querySelectorAll('form.form.form__request');

  forms.forEach(form => {
    const submit = form.querySelector('button.button-request');
    const inputsRequired = form.querySelectorAll('input[type="text"][required="required"], input[type="email"][required="required"], input[type="tel"][required="required"]');
    const checkboxRequired = form.querySelectorAll('input[type="checkbox"][required="required"]');

    function hasFilledInput() {
      let isFilled = true;

      inputsRequired.forEach(input => {
        if (!input.value.trim()) {
          isFilled = false;
        }
      });

      checkboxRequired.forEach(checkbox => {
        if (!checkbox.checked) {
          isFilled = false;
        };
      })

      submit.disabled = !isFilled;
    }

    form.addEventListener('input', hasFilledInput);
    form.addEventListener('change', hasFilledInput);

    form.addEventListener('submit', e => {
      if (submit.disabled) {
        e.preventDefault;
      }
    })

    hasFilledInput();
  })
})
