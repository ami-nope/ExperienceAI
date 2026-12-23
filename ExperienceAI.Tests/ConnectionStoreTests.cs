using System.IO;
using System.Security.Cryptography;
using System.Text;
using ExperienceAI;
using Xunit;

namespace ExperienceAI.Tests;

public sealed class ConnectionStoreTests
{
    [Fact]
    public void EncryptedProfileSurvivesRestartAndRequiresExactAddress()
    {
        var directory = Directory.CreateTempSubdirectory("ExperienceAI-test-");
        try
        {
            var profile = new ConnectionProfile { Endpoint = "wss://example.test/one", Token = Guid.NewGuid().ToString() };
            var store = new ConnectionStore(directory.FullName);
            Assert.Null(store.Load());
            store.Save(profile);
            var bytes = File.ReadAllBytes(Assert.Single(directory.GetFiles()).FullName);
            Assert.Equal(-1, bytes.AsSpan().IndexOf(Encoding.UTF8.GetBytes(profile.Token)));
            Assert.Equal(-1, bytes.AsSpan().IndexOf(Encoding.UTF8.GetBytes(profile.Endpoint)));
            var reopened = new ConnectionStore(directory.FullName).Load();
            Assert.NotNull(reopened);
            Assert.Equal(profile.Token, reopened.Token);
            Assert.True(reopened.Matches(profile.Endpoint));
            Assert.False(reopened.Matches("wss://other.test/one"));
            Assert.False(reopened.Matches("wss://example.test/two"));
            Assert.False(reopened.Matches("wss://example.test/one?redirect"));
            store.Save(new ConnectionProfile { Endpoint = profile.Endpoint, Token = "replacement" });
            Assert.Equal("replacement", store.Load()?.Token);
            store.Forget();
            store.Forget();
            Assert.Null(store.Load());
        }
        finally { directory.Delete(true); }
    }

    [Fact]
    public void CorruptProfileCanBeForgotten()
    {
        var directory = Directory.CreateTempSubdirectory("ExperienceAI-test-");
        try
        {
            var store = new ConnectionStore(directory.FullName);
            File.WriteAllBytes(Path.Combine(directory.FullName, "connection.dat"), [1, 2, 3]);
            Assert.Throws<CryptographicException>(() => store.Load());
            store.Forget();
            Assert.Null(store.Load());
        }
        finally { directory.Delete(true); }
    }

    [Theory]
    [InlineData(0x0200, 0, false)]
    [InlineData(0x0201, 0, true)]
    [InlineData(0x0201, 1, false)]
    [InlineData(0x0204, 0, true)]
    [InlineData(0x020A, 0, true)]
    [InlineData(0x020E, 0, true)]
    public void OnlyDeliberatePhysicalMouseActionsPause(int message, uint flags, bool expected) =>
        Assert.Equal(expected, ManualInputMonitor.IsManualMouseAction(message, flags));
}
