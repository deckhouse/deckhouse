# Builds the sidebar of the Terraform providers listed in _data/tfproviders.yml from their pages.
#
# A sidebar entry with the tfProviders key gets a folder for every provider: the title comes from
# the provider's title, the items from the pages under its urlPath (the pages are imported and
# converted at build time by _tools/prepare_tfprovider_docs.sh):
#
#   - title:
#       en: Terraform providers
#       ru: Провайдеры Terraform
#     tfProviders: true
#
# A provider is skipped when the build has no pages of it, and the entry is removed when no provider
# is left (e.g. in an edition that does not import the documentation).
#
# The hook runs on post_read, so the breadcrumbs and the prev/next links, which are built
# from the sidebars on pre_render, already see the generated entries.

module TfProviderSidebar
  KEY = 'tfProviders'.freeze

  OVERVIEW_TITLE = { 'en' => 'Overview', 'ru' => 'Обзор' }.freeze

  # Directories of the tfplugindocs layout, in the order they appear in the sidebar.
  SECTIONS = {
    'resources' => { 'en' => 'Resources', 'ru' => 'Ресурсы' },
    'data-sources' => { 'en' => 'Data sources', 'ru' => 'Источники данных' }
  }.freeze

  module_function

  # Returns the entries with every tfProviders entry expanded.
  # An entry without providers is dropped together with the folders it leaves empty.
  def expand_entries(entries, providers, pages_by_url)
    entries.filter_map do |entry|
      next entry unless entry.is_a?(Hash)

      if entry.key?(KEY)
        folders = providers_folders(providers, pages_by_url)
        next if folders.empty?

        entry = entry.reject { |key, _| key == KEY }
        entry['folders'] = folders
        next entry
      end

      next entry unless entry['folders'].is_a?(Array) && !entry['folders'].empty?

      entry['folders'] = expand_entries(entry['folders'], providers, pages_by_url)
      next if entry['folders'].empty? && !entry.key?('url')

      entry
    end
  end

  # One folder per provider of _data/tfproviders.yml that has pages, in the order of the file.
  def providers_folders(providers, pages_by_url)
    providers.filter_map do |name, provider|
      title = provider['title'] if provider.is_a?(Hash)
      url_path = provider['urlPath'] if provider.is_a?(Hash)
      unless title.is_a?(Hash) && title['en'] && title['ru'] && url_path.is_a?(String) && !url_path.empty?
        raise "Terraform provider '#{name}' in _data/tfproviders.yml must have title.en, title.ru and urlPath."
      end

      folders = provider_folders("/#{url_path.delete_prefix('/')}", pages_by_url)
      next if folders.empty?

      { 'title' => title.dup, 'folders' => folders }
    end
  end

  # pages_by_url: { '/reference/providers/commander/resources/cluster.html' => { 'en' => page, 'ru' => page } }
  def provider_folders(base_url, pages_by_url)
    base_url = "#{base_url}/" unless base_url.end_with?('/')
    section_items = Hash.new { |hash, key| hash[key] = [] }
    folders = []

    pages_by_url.keys.sort.each do |url|
      next unless url.start_with?(base_url)

      path = url.delete_prefix(base_url)
      if path.empty?
        folders << { 'title' => OVERVIEW_TITLE.dup, 'url' => url }
        next
      end

      section, name = path.split('/', 2)
      unless SECTIONS.key?(section) && name && !name.include?('/')
        raise "Terraform provider page #{url} is not in a known section (#{SECTIONS.keys.join(', ')}). " \
              'Add the section to _plugins/tfprovider_sidebar.rb.'
      end

      section_items[section] << { 'title' => item_title(pages_by_url[url]), 'url' => url }
    end

    SECTIONS.each do |section, title|
      next if section_items[section].empty?

      folders << { 'title' => title.dup, 'folders' => section_items[section] }
    end

    folders
  end

  # The name of the object from the page title: "commander_cluster (Resource)" and
  # "Resource: commander_cluster" both give "commander_cluster". A title without such a name is kept as is.
  # A language without a page gets no title, so the sidebar of that language skips the entry.
  def item_title(pages_by_lang)
    pages_by_lang.transform_values do |page|
      title = page.data['title'].to_s
      title[/\b[a-z][a-z0-9]*(?:_[a-z0-9]+)+\b/] || title
    end
  end

  def pages_by_url(site)
    result = {}
    site.pages.each do |page|
      match = page.url.match(%r{\A/(en|ru)(/.*)\z})
      next unless match

      (result[match[2].sub(%r{/index\.html\z}, '/')] ||= {})[match[1]] = page
    end
    result
  end
end

Jekyll::Hooks.register :site, :post_read do |site|
  sidebars = site.data['sidebars']
  next unless sidebars.is_a?(Hash)

  providers = site.data['tfproviders'] || {}
  pages_by_url = nil
  sidebars.each_value do |sidebar|
    next unless sidebar.is_a?(Hash) && sidebar['entries'].is_a?(Array)

    pages_by_url ||= TfProviderSidebar.pages_by_url(site)
    sidebar['entries'] = TfProviderSidebar.expand_entries(sidebar['entries'], providers, pages_by_url)
  end
end
