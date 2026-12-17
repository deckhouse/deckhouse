#!/bin/bash

# Copyright 2026 Flant JSC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Converts the documentation of a Terraform provider (tfplugindocs layout: index.md, resources/,
# data-sources/, with <name>.ru.md translations next to the English pages) into pages of the site.
#
# Usage: prepare_tfprovider_docs.sh <dir> <url-path> <version>
#   <dir>       directory with the provider documentation, converted in place;
#   <url-path>  path of the section on the site without the language, e.g. reference/providers/commander;
#   <version>   version of the provider the documentation belongs to, e.g. v0.1.2.
#
# For every page the script:
# - adds title, permalink, lang and tfProviderVersion to the front matter: the language comes from the file name
#   (<name>.ru.md is Russian), the permalink from the file path, the title from the first H1;
# - removes that H1, because the page layout renders the title;
# - rewrites relative links to other pages: x.md and x.ru.md become x.html, index.md becomes its directory;
# - puts the provider version at the top of the overview page (index.md).

set -euo pipefail

if [ $# -ne 3 ] || [ -z "$3" ]; then
  echo "Usage: $0 <dir> <url-path> <version>" >&2
  exit 1
fi

docs_dir=${1%/}
url_path=${2#/}
url_path=${url_path%/}
version=$3

if [ ! -d "$docs_dir" ]; then
  echo "$0: directory '$docs_dir' not found" >&2
  exit 1
fi

convert_page() {
  local file=$1 lang=$2 permalink=$3 overview=$4

  awk -v lang="$lang" -v permalink="$permalink" -v file="$file" -v version="$version" -v overview="$overview" '
    function fail(message) {
      print file ": " message > "/dev/stderr"
      failed = 1
      exit 1
    }

    # Returns the link target converted to the URL of the page on the site.
    function convert_target(target,    path, anchor, pos) {
      if (target ~ /^[a-zA-Z][a-zA-Z0-9+.-]*:/ || target ~ /^[#\/]/) {
        return target
      }
      path = target
      anchor = ""
      pos = index(target, "#")
      if (pos > 0) {
        path = substr(target, 1, pos - 1)
        anchor = substr(target, pos)
      }
      if (path !~ /\.md$/) {
        return target
      }
      sub(/(\.ru)?\.md$/, "", path)
      if (path == "index") {
        return "./" anchor
      }
      if (path ~ /\/index$/) {
        return substr(path, 1, length(path) - 5) anchor
      }
      return path ".html" anchor
    }

    function convert_links(line,    result, target) {
      result = ""
      while (match(line, /\]\([^)]*\)/)) {
        target = substr(line, RSTART + 2, RLENGTH - 3)
        result = result substr(line, 1, RSTART + 1) convert_target(target) ")"
        line = substr(line, RSTART + RLENGTH)
      }
      return result line
    }

    { lines[NR] = $0 }

    END {
      if (failed) {
        exit 1
      }
      # A page may have no front matter: tfplugindocs does not require it.
      front_matter_end = 0
      if (lines[1] == "---") {
        for (i = 2; i <= NR; i++) {
          if (lines[i] == "---") {
            front_matter_end = i
            break
          }
          if (lines[i] ~ /^(title|permalink|lang|tfProviderVersion):/) {
            fail("front matter already has " lines[i])
          }
        }
        if (!front_matter_end) {
          fail("front matter is not closed")
        }
      }

      title_line = 0
      in_code = 0
      for (i = front_matter_end + 1; i <= NR; i++) {
        if (lines[i] ~ /^ *```/) {
          in_code = !in_code
        } else if (!in_code && lines[i] ~ /^# /) {
          title_line = i
          break
        }
      }
      if (!title_line) {
        fail("no H1 heading to take the title from")
      }
      title = substr(lines[title_line], 3)
      sub(/ +$/, "", title)
      gsub(/\\/, "\\\\", title)
      gsub(/"/, "\\\"", title)

      print "---"
      for (i = 2; i < front_matter_end; i++) {
        print lines[i]
      }
      print "title: \"" title "\""
      print "permalink: " permalink
      print "lang: " lang
      print "tfProviderVersion: \"" version "\""
      print "---"
      if (overview) {
        print ""
        print (lang == "ru" ? "Версия провайдера" : "Provider version") ": `" version "`."
        print ""
      }

      in_code = 0
      # Skip the blank line after the removed H1 as well.
      skip_blank = 0
      for (i = front_matter_end + 1; i <= NR; i++) {
        if (i == title_line) {
          skip_blank = (lines[i - 1] == "" || i == front_matter_end + 1)
          continue
        }
        if (skip_blank) {
          skip_blank = 0
          if (lines[i] == "") {
            continue
          }
        }
        # The body of the overview page starts right after the blank line that follows the version.
        if (overview && !body_started && lines[i] == "") {
          continue
        }
        body_started = 1
        if (lines[i] ~ /^ *```/) {
          in_code = !in_code
          print lines[i]
        } else if (in_code) {
          print lines[i]
        } else {
          print convert_links(lines[i])
        }
      }
    }
  ' "$file" > "$file.tmp" || { rm -f "$file.tmp"; exit 1; }
  mv -f "$file.tmp" "$file"
}

count=0
while IFS= read -r file; do
  page=${file#"$docs_dir"/}
  if [[ $page == *.ru.md ]]; then
    lang=ru
    page=${page%.ru.md}
  else
    lang=en
    page=${page%.md}
  fi

  overview=0
  if [[ $page == index ]]; then
    permalink="$lang/$url_path/"
    overview=1
  elif [[ $page == */index ]]; then
    permalink="$lang/$url_path/${page%index}"
  else
    permalink="$lang/$url_path/$page.html"
  fi

  convert_page "$file" "$lang" "$permalink" "$overview"
  count=$((count + 1))
done < <(find "$docs_dir" -type f -name '*.md' | sort)

if [ "$count" -eq 0 ]; then
  echo "$0: no pages found in '$docs_dir'" >&2
  exit 1
fi

echo "Converted $count Terraform provider pages in '$docs_dir'."
