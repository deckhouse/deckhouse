{%- include getting_started/global/partials/NOTICES_ENVIRONMENT.liquid %}

Чтобы развернуть Deckhouse Platform на встроенной виртуализации и иметь интеграцию (например, заказ узлов для вложенного кластера в виртуализации), необходимо выполнить предварительную настройку. Для этого создайте пользователя (ServiceAccount), назначьте ему права и получите kubeconfig.

Ресурсы нового кластера создаются в одном неймспейсе кластера с виртуализацией, и ServiceAccount получает права только в этом неймспейсе.
Если кластер с виртуализацией используется совместно с другими командами, выберите неймспейс своего проекта.
Чтобы создать ServiceAccount и назначить ему роль, требуются [права администратора в выбранном неймспейсе](/products/kubernetes-platform/documentation/v1/admin/configuration/access/authorization/rbac-experimental.html#use-роли).

1. Создайте пользователя (ServiceAccount и токен), выполнив следующую команду:

   ```bash
   d8 k create -f -<<EOF
   apiVersion: v1
   kind: ServiceAccount
   metadata:
     name: sa-demo
     namespace: <NAMESPACE>
   ---
   apiVersion: v1
   kind: Secret
   metadata:
     name: sa-demo-token
     namespace: <NAMESPACE>
     annotations:
       kubernetes.io/service-account.name: sa-demo
   type: kubernetes.io/service-account-token
   EOF
   ```

   Вместо `<NAMESPACE>` укажите выбранный неймспейс.
{%- if page.gs_installer %}
   Этот же неймспейс укажите в поле «Проект» в параметрах подключения к облачному провайдеру [на шаге «Базовые параметры установки»](step5.html).
{%- else %}
   Этот же неймспейс укажите в параметре `provider.parameters.namespace` файла `config.yml` [на шаге «Установка»](step4.html).
{%- endif %}

1. Назначьте созданному пользователю роль. Для этого выполните:

   ```bash
   d8 k create -f -<<EOF
   apiVersion: rbac.authorization.k8s.io/v1
   kind: RoleBinding
   metadata:
     name: sa-demo-rb
     namespace: <NAMESPACE>
   subjects:
     - kind: ServiceAccount
       name: sa-demo
       namespace: <NAMESPACE>
   roleRef:
     kind: ClusterRole
     name: d8:use:role:manager
     apiGroup: rbac.authorization.k8s.io
   EOF
   ```

1. Опубликуйте API Kubernetes кластера виртуализации через Ingress-контроллер. Откройте настройки модуля `control-plane-manager`:

   ```shell
   d8 k edit mc control-plane-manager
   ```

1. Добавьте следующую секцию в блок [`spec.settings`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig-v1alpha1-spec-settings) и сохраните изменения:

   ```yaml
   apiserver:
     publishAPI:
       ingress:
         enabled: true
   ```

1. Сгенерируйте kubeconfig, который будет использоваться в файле первичной конфигурации кластера на следующем шаге:

   ```bash
   cat <<EOF > kubeconfig
   apiVersion: v1
   clusters:
   - cluster:
       server: https://<KUBE-APISERVER-URL>   # Замените на реальный адрес API-сервера кластера.
     name: <CLUSTER-NAME>                     # Замените на имя кластера.
   contexts:
   - context:
       cluster: <CLUSTER-NAME>                # Замените на имя кластера.
       user: sa-demo
       namespace: <NAMESPACE>
     name: sa-demo-context
   current-context: sa-demo-context
   kind: Config
   preferences: {}
   users:
   - name: sa-demo
     user:
       token: $(d8 k get secret sa-demo-token -n <NAMESPACE> -o json | jq -rc .data.token | base64 -d)
   EOF
   ```

   Закодируйте сгенерированный kubeconfig в кодировке Base64 (укажите его в секрете `d8-credentials` в поле `stringData.secret` файла первичной конфигурации):

   ```bash
   base64 kubeconfig | tr -d '\n'
   ```
