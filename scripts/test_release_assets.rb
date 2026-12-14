# Run on macOS with: ruby scripts/test_release_assets.rb
#
# What has to hold for every release, whatever the build left in a
# platform's folder and whatever the tag is called: a download from the
# release is a file the build made, the macOS bundle as a ZIP that
# unpacks to the bundle alone, with its program executable, its links and
# its extended attributes as the build left them, and under a name with
# the spaces as dashes, and it is listed with its SHA-256 in the one
# manifest that carries its platform's name, which is uploaded with them
# to the tag's release of the repository. The workflow's own steps after
# the build run here in their order, on the drawn build output, with a gh
# that refuses what the real one refuses and writes down what it is asked
# to upload.
#
# Not in range here: the draft-release job, the step that checks the tag
# against the version, `permissions`, the signing env of the build, and
# the platforms the build runs on. The build is not run, so what it
# leaves is drawn.
#
# An optional workflow file runs the same assertions against another
# revision of the release workflow, such as one from before a fix.
#
# RELEASE_ASSETS_SEED and RELEASE_ASSETS_CASES choose the releases that
# are drawn after the fixed ones. A failure prints its seed, and replays
# with RELEASE_ASSETS_SEED set to it and RELEASE_ASSETS_CASES to the same
# number; a rarer build output needs more cases.
require 'digest'
require 'fileutils'
require 'tmpdir'
require 'yaml'

REPOSITORY = 'lianxin255/jumpboard'
TARGET = { 'macOS' => 'darwin-universal', 'Windows' => 'windows-amd64' }.freeze
PRODUCTS = ['JumpBoard', 'Jump Board'].freeze
ICON_SOURCES = %w[icon.png icon.svg].freeze
# The extended attribute the fixture gives one file of the bundle, whose
# survival of the ZIP the unpacked bundle is held to.
XATTR = 'com.jumpboard.release'
TEXT = [*'a'..'z', *'A'..'Z', *'0'..'9', ' ', "\n", "\t", '"', "'", '\\', 'é', '跳'].freeze

def draw_bytes(rng, max_length)
  Array.new(rng.rand(max_length)) { TEXT.sample(random: rng) }.join.b
end

def draw_version(rng)
  core = Array.new(3) { rng.rand(0..20).to_s }.join('.')
  case rng.rand(4)
  when 0 then core
  when 1 then "#{core}-beta.#{rng.rand(0..9)}"
  when 2 then "#{core}-rc#{rng.rand(0..9)}"
  else "#{core}+build.#{rng.rand(1..99)}"
  end
end

def draw_name(rng)
  Array.new(rng.rand(1..12)) { ('a'..'z').to_a.sample(random: rng) }.join
end

# What the build left in a platform's folder for one release: files by
# name, and the macOS bundle as its name and what a download of it has to
# give back. :first is the v1.2.0 tag's output, whose names carry spaces.
# :current is what mygo writes now, with its signed update files when the
# key was there. The icon sources are the resources folder, which mygo
# copies next to the Windows executable and into the bundle on macOS, at
# v0.6.4 as at v0.10.0. The bytes are the draw's.
def build_output(rng, shape, platform, product, version, signing)
  slug = product.downcase.tr(' ', '-')
  target = TARGET.fetch(platform)
  files = {}
  bundle = nil
  case [shape, platform]
  when [:first, 'macOS']
    files["#{product} #{version}.dmg"] = draw_bytes(rng, 400)
  when [:first, 'Windows']
    files["#{product}.exe"] = draw_bytes(rng, 400)
    files["#{product} Setup #{version} amd64.exe"] = draw_bytes(rng, 400)
  when [:current, 'macOS']
    files["#{slug}-#{version}.dmg"] = draw_bytes(rng, 400)
    files['install.sh'] = draw_bytes(rng, 400)
  when [:current, 'Windows']
    files['.mygo-files'] = draw_bytes(rng, 400)
    files["#{product}.exe"] = draw_bytes(rng, 400)
    files['ghostty-vt.dll'] = draw_bytes(rng, 400)
    files['install.ps1'] = draw_bytes(rng, 400)
    files["#{slug}-setup-#{version}-amd64.exe"] = draw_bytes(rng, 400)
  end
  bundle = ["#{product}.app", bundle_inside(rng, product, version)] if platform == 'macOS'
  ICON_SOURCES.each { |name| files[name] = draw_bytes(rng, 400) } if platform == 'Windows'
  if shape == :current && signing != :none
    files["#{slug}-#{version}-#{target}.tar.gz"] = draw_bytes(rng, 400)
    files["update-#{target}.json"] = draw_bytes(rng, 400)
    if signing == :with_delta
      files["#{slug}-#{draw_version(rng)}-to-#{version}-#{target}.delta"] = draw_bytes(rng, 400)
    end
  end
  { files: files, bundle: bundle }
end

# What the build made of the macOS bundle, the bundle itself and what is
# in it, each entry as the unpacked ZIP is held to it: the permission
# bits ls prints, a file's bytes and the extended attributes it carries,
# a link's target. The program is executable, as one that is not would
# not start once unzipped. One resource carries an extended attribute,
# which ditto keeps through the ZIP and other archive tools drop. One is
# a link to the program.
def bundle_inside(rng, product, version)
  {
    '.' => { 'mode' => '755' },
    'Contents' => { 'mode' => '755' },
    'Contents/Info.plist' => { 'mode' => '644', 'bytes' => draw_bytes(rng, 400) },
    'Contents/MacOS' => { 'mode' => '755' },
    "Contents/MacOS/#{product}" => { 'mode' => '755', 'bytes' => draw_bytes(rng, 400) },
    'Contents/Resources' => { 'mode' => '755' },
    "Contents/Resources/fixture #{draw_name(rng)} 跳.txt" =>
      { 'mode' => '644', 'bytes' => draw_bytes(rng, 400), 'xattrs' => { XATTR => "#{product} #{version}" } },
    "Contents/Resources/#{draw_name(rng)}" => { 'link' => "../MacOS/#{product}" }
  }
end

# Puts the bundle on disk as the build leaves it.
def write_bundle(dir, bundle)
  name, inside = bundle
  inside.each do |path, what|
    full = File.join(dir, name, path)
    if what.key?('link')
      File.symlink(what['link'], full)
      next
    end
    if what.key?('bytes')
      FileUtils.mkdir_p(File.dirname(full))
      File.binwrite(full, what['bytes'])
    else
      FileUtils.mkdir_p(full)
    end
    File.chmod(what['mode'].to_i(8), full)
    what.fetch('xattrs', {}).each do |key, value|
      system('/usr/bin/xattr', '-w', key, value, full) || raise("Could not give #{full} the attribute #{key}")
    end
  end
end

# The downloads the platform's manifest has to account for: every file the
# build made but for the icon sources, which are inputs, and its own
# bookkeeping, whose names start with a dot; each under its name with
# spaces as dashes, and the bundle as the ZIP of it.
def downloads_of(output)
  names = output[:files].keys.reject { |name| name.start_with?('.') || ICON_SOURCES.include?(name) }
  names.map! { |name| name.tr(' ', '-') }
  names << "#{output[:bundle][0].sub(/\.app\z/, '')}-macos.zip".tr(' ', '-') if output[:bundle]
  names.sort
end

# What is under a directory, by path from it and the directory itself as
# '.', each entry as what tells it from another: the permission bits ls
# prints, a file's bytes and the named extended attributes it carries, a
# link's target.
def tree(dir, xattr_names)
  found = { '.' => { 'mode' => format('%03o', File.stat(dir).mode & 0o777) } }
  Dir.glob('**/*', File::FNM_DOTMATCH, base: dir).each do |path|
    next if ['.', '..'].include?(File.basename(path))
    full = File.join(dir, path)
    if File.symlink?(full)
      found[path] = { 'link' => File.readlink(full) }
      next
    end
    stat = File.stat(full)
    entry = { 'mode' => format('%03o', stat.mode & 0o777) }
    unless stat.directory?
      entry['bytes'] = File.binread(full)
      carried = xattrs_of(full, xattr_names)
      entry['xattrs'] = carried unless carried.empty?
    end
    found[path] = entry
  end
  found
end

# The values of the named extended attributes a file carries, as bytes;
# the ones it does not carry are left out.
def xattrs_of(path, names)
  names.map do |name|
    hex = IO.popen(['/usr/bin/xattr', '-px', name, path], err: File::NULL) { |output| output.read }
    value = [hex.gsub(/\s+/, '')].pack('H*')
    [name, value] unless value.empty?
  end.compact.to_h
end

# An entry for an error message: its bytes as how many there are.
def brief(what)
  what&.transform_values do |value|
    value.is_a?(String) && value.encoding == Encoding::BINARY ? "#{value.bytesize} bytes" : value
  end
end

# The values GitHub gives a step's expressions in this run.
def resolve(text, values)
  text.gsub(/\$\{\{\s*([^{}]+?)\s*\}\}/) do
    name = Regexp.last_match(1)
    values.fetch(name) { raise "The workflow asks for #{name.inspect}, which this test does not supply" }
  end
end

# The variables the test keeps to itself: a step's env is applied over the
# test's, but does not replace these.
RESERVED = %w[PATH HOME TMPDIR UPLOAD_ARGS].freeze

# One step as the runner runs it, and what it printed to stderr: the pair
# is whether it succeeded and that text, so that a failure can quote it.
def run_step(step, root, values, path, extra_env = {})
  env = { 'PATH' => path, 'HOME' => root, 'TMPDIR' => root, 'GITHUB_REPOSITORY' => REPOSITORY,
          'GITHUB_REF_NAME' => "v#{values.fetch('version')}" }.merge(extra_env)
  step.fetch('env', {}).each { |key, value| env[key] = resolve(value.to_s, values) unless RESERVED.include?(key) }
  err = File.join(root, 'stderr')
  succeeded = system(env, '/bin/bash', '--noprofile', '--norc', '-eo', 'pipefail', '-c', resolve(step.fetch('run'), values),
                     chdir: root, unsetenv_others: true, err: err)
  [succeeded, File.read(err)]
end

def check_packaged(dir, output, platform, root, where)
  manifest = "SHA256SUMS-#{platform}"
  expected = downloads_of(output)
  # The build's own bookkeeping, which stays in the folder, unlisted and
  # unuploaded.
  dotfiles = output[:files].keys.select { |name| name.start_with?('.') }
  entries = Dir.children(dir).sort
  unless entries == (expected + [manifest] + dotfiles).sort
    raise "#{where}: after packaging the folder holds #{(entries - expected - [manifest] - dotfiles).inspect} " \
           "and lacks #{((expected + [manifest] + dotfiles) - entries).inspect}"
  end

  listed = File.readlines(File.join(dir, manifest), chomp: true).map do |row|
    # One row per download: the digest, a space, then a space for a file
    # taken as text or an asterisk for one taken as bytes, then the name.
    unless row =~ /\A([0-9a-f]{64}) ([ *])(.+)\z/
      raise "#{where}: #{manifest} has a row that is not a SHA-256 digest and a name: #{row.inspect}"
    end
    [Regexp.last_match(3), Regexp.last_match(1)]
  end
  listed_names = listed.map(&:first)
  unless listed_names.sort == expected
    raise "#{where}: #{manifest} lists #{(listed_names - expected).inspect} " \
           "and leaves out #{(expected - listed_names).inspect}"
  end
  listed.each do |name, digest|
    next if digest == Digest::SHA256.file(File.join(dir, name)).hexdigest
    raise "#{where}: #{manifest} gives a digest that is not the SHA-256 of #{name}"
  end

  output[:files].each do |name, bytes|
    next if ICON_SOURCES.include?(name)
    next if File.binread(File.join(dir, name.tr(' ', '-'))) == bytes
    raise "#{where}: #{name} did not reach the release as the build wrote it"
  end
  return unless output[:bundle]

  name, inside = output[:bundle]
  zip = "#{name.sub(/\.app\z/, '')}-macos.zip".tr(' ', '-')
  unpack = File.join(root, 'unpacked')
  system('/usr/bin/ditto', '-x', '-k', File.join(dir, zip), unpack) || raise("#{where}: #{zip} does not unpack")
  top = Dir.children(unpack).sort
  raise "#{where}: #{zip} unpacks to #{top.inspect}, not to #{name} alone" unless top == [name]

  unpacked = tree(File.join(unpack, name), [XATTR])
  return if unpacked == inside
  differ = (unpacked.keys | inside.keys).select { |path| unpacked[path] != inside[path] }
  changed = differ.map do |path|
    "#{path} as #{brief(unpacked[path]).inspect} for the build's #{brief(inside[path]).inspect}"
  end
  raise "#{where}: #{zip} unpacks #{changed.join(', ')}"
end

# The names gh was asked to upload from the platform's folder, after
# checking that the upload goes to the tag's release of the repository.
# Nothing written down means gh refused.
def uploads_from(args_file, folder, version, where)
  args = File.exist?(args_file) ? File.readlines(args_file, chomp: true) : []
  raise "#{where}: gh uploaded nothing, so it refused or was not asked" if args.empty?

  at = args.drop(3).index('--repo')
  unless args.first(3) == %w[release upload].push("v#{version}") && at && args.at(3 + at + 1) == REPOSITORY
    raise "#{where}: gh was asked #{args.inspect}"
  end
  args[3, at].map { |file| file.start_with?("#{folder}/") ? file.delete_prefix("#{folder}/") : file }
end

workflow_path = ARGV.fetch(0, File.expand_path('../.github/workflows/release.yml', __dir__))
workflow = YAML.safe_load(File.read(workflow_path))
build = workflow.fetch('jobs').fetch('build')
steps = build.fetch('steps')
# The steps after the build run in the workflow's own order, so that one
# which runs before what it needs is caught as well as one that is wrong.
built_at = steps.index { |step| step['name'] == 'Build' }
raise "Missing the Build step in #{workflow_path}" unless built_at
after_build = steps.drop(built_at + 1)
after_build.each do |step|
  raise "This test does not run the #{step['name']} step" unless step['shell'] == 'bash' && step['run']
end
unless after_build.any? { |step| step['name'].to_s.start_with?('Upload') }
  raise "Missing an upload step in #{workflow_path}"
end
legs = build.fetch('strategy').fetch('matrix').fetch('include')
unless legs.map { |leg| leg['name'] }.sort == %w[Windows macOS]
  raise "Unexpected build legs #{legs.map { |leg| leg['name'] }.inspect}"
end

seed = Integer(ENV.fetch('RELEASE_ASSETS_SEED', '20261212'))
rng = Random.new(seed)
# The two releases this workflow built, as their builds came out, then
# every other way the build can come out.
releases = [
  { version: '1.2.0', shape: :first, product: 'JumpBoard', signing: :none },
  { version: '1.2.1', shape: :current, product: 'JumpBoard', signing: :none },
  { version: '1.3.0', shape: :current, product: 'JumpBoard', signing: :signed },
  { version: '1.4.0', shape: :current, product: 'JumpBoard', signing: :with_delta },
  { version: '1.5.0-beta.1', shape: :current, product: 'Jump Board', signing: :with_delta },
  { version: '1.5.0', shape: :first, product: 'Jump Board', signing: :none },
]
Integer(ENV.fetch('RELEASE_ASSETS_CASES', '6')).times do
  shape = rng.rand(2).zero? ? :first : :current
  releases << { version: draw_version(rng), shape: shape, product: PRODUCTS.sample(random: rng),
                signing: shape == :current ? %i[none signed with_delta].sample(random: rng) : :none }
end
puts "release assets property: #{releases.size} releases, seed #{seed}"

Dir.mktmpdir('jumpboard-release-') do |tmp|
  # gh as the test needs it: it refuses what the real one refuses — no
  # token, a flag it does not know, and assets the release already holds,
  # as on a re-run, without --clobber — and writes down what it is asked
  # to upload.
  gh_dir = File.join(tmp, 'gh')
  FileUtils.mkdir_p(gh_dir)
  File.write(File.join(gh_dir, 'gh'), <<~'SH')
    #!/bin/sh
    [ -n "${GH_TOKEN:-}" ] || { echo "gh: no token: set GH_TOKEN" >&2; exit 1; }
    clobbered=
    for argument in "$@"; do
      case $argument in
        --clobber) clobbered=1 ;;
        --repo) ;;
        -*) echo "gh: unknown flag: $argument" >&2; exit 1 ;;
      esac
    done
    [ -n "$clobbered" ] || { echo "gh: the release already holds assets of these names: upload with --clobber" >&2; exit 1; }
    printf '%s\n' "$@" > "$UPLOAD_ARGS"
  SH
  File.chmod(0o755, File.join(gh_dir, 'gh'))

  # A runner with every program of the system folders but shasum, and
  # with coreutils' checksum programs, each this machine's shasum at that
  # length. The programs are linked as the folders hold them rather than
  # listed, so that a step which calls one more of them is not failed for
  # the runner's lack of it.
  without_shasum = File.join(tmp, 'without-shasum')
  FileUtils.mkdir_p(without_shasum)
  # shasum is what the runner lacks, and the two others what it has for it.
  absent = %w[shasum sha1sum sha256sum]
  %w[/usr/bin /bin].each do |folder|
    Dir.children(folder).each do |name|
      program = File.join(folder, name)
      link = File.join(without_shasum, name)
      next if absent.include?(name) || File.directory?(program) || !File.executable?(program)
      next if File.exist?(link) || File.symlink?(link)
      FileUtils.ln_s(program, link)
    end
  end
  { 'sha1sum' => 1, 'sha256sum' => 256 }.each do |tool, bits|
    program = File.join(without_shasum, tool)
    File.write(program, "#!/bin/sh\nexec /usr/bin/shasum -a #{bits} \"$@\"\n")
    File.chmod(0o755, program)
  end

  # Each release goes through the workflow twice: on a runner that has
  # shasum, and on one that has only sha256sum.
  runs = 0
  { 'shasum' => '/usr/bin:/bin', 'sha256sum' => without_shasum }.each do |tool, path|
    releases.each do |release|
      runs += 1
      root = File.join(tmp, "run-#{runs}")
      FileUtils.mkdir_p(root)
      upload_args = File.join(root, 'upload-args')
      counts = {}
      legs.each do |leg|
        platform = leg.fetch('name')
        folder = leg.fetch('dir')
        dir = File.join(root, folder)
        FileUtils.mkdir_p(dir)
        output = build_output(rng, release[:shape], platform, release[:product], release[:version], release[:signing])
        output[:files].each { |name, bytes| File.binwrite(File.join(dir, name), bytes) }
        write_bundle(dir, output[:bundle]) if output[:bundle]
        where = "#{platform} v#{release[:version]} (#{release[:shape]}, #{release[:signing]}, #{tool})"
        values = { 'matrix.name' => platform, 'matrix.dir' => folder, 'github.token' => 'test-token',
                   'version' => release[:version] }
        uploads = []
        after_build.each do |step|
          upload = step['name'].to_s.start_with?('Upload')
          step_path = upload ? "#{gh_dir}:/usr/bin:/bin" : path
          succeeded, stderr = run_step(step, root, values, step_path, 'UPLOAD_ARGS' => upload_args)
          raise "#{where}: #{step['name']} failed\n#{stderr}" unless succeeded
          uploads.concat(uploads_from(upload_args, folder, release[:version], where)) if upload
        end
        check_packaged(dir, output, platform, root, where)

        wanted = downloads_of(output) + ["SHA256SUMS-#{platform}"]
        unless uploads.sort == wanted.sort
          raise "#{where}: the upload has #{(uploads - wanted).inspect} and leaves out #{(wanted - uploads).inspect}"
        end
        counts[platform] = uploads.size

        # The upload has to fail when gh does: one that hides the failure,
        # say with "|| true", leaves the release short of files and the
        # run green. So it runs once more with no token, which gh refuses,
        # and has to fail.
        after_build.each do |step|
          next unless step['name'].to_s.start_with?('Upload')
          refused = File.join(root, 'upload-refused')
          succeeded, stderr = run_step(step, root, values.merge('github.token' => ''), "#{gh_dir}:/usr/bin:/bin",
                                       'UPLOAD_ARGS' => refused)
          raise "#{where}: #{step['name']} exits 0 when gh refuses, so a failed upload would pass as a release\n#{stderr}" if succeeded
        end
      end
      summary = counts.map { |platform, count| "#{platform} #{count} files" }.join(', ')
      puts "v#{release[:version]} (#{release[:shape]}, #{release[:signing]}) with #{tool}: #{summary}"
    end
  end
end
puts "release assets property held for #{releases.size} releases on 2 platforms with 2 checksum tools"
